package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
)

const (
	terminalReadMaxLines = 200
	terminalReadMaxBytes = 16 << 10
	terminalPollInterval = 120 * time.Millisecond
	terminalQuietFor     = 350 * time.Millisecond
	terminalOpenCols     = 120
	terminalOpenRows     = 32
)

type terminalDaemon interface {
	terminalClient(ctx context.Context, start bool) (ptyv1connect.TerminalSessionsServiceClient, error)
}

type readCursors struct {
	mu sync.Mutex
	at map[string]uint64
}

func cursorKey(conv, terminal string) string { return conv + "\x00" + terminal }

func (r *readCursors) get(conv, terminal string) (uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	off, ok := r.at[cursorKey(conv, terminal)]
	return off, ok
}

func (r *readCursors) set(conv, terminal string, off uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at == nil || len(r.at) > 4096 {
		r.at = map[string]uint64{}
	}
	r.at[cursorKey(conv, terminal)] = off
}

func terminalToolDescriptors(owner string) []*harnessv1.CapabilityToolDescriptor {
	tool := func(name, title, desc, schema string, risk harnessv1.CapabilityRiskLevel, readOnly bool) *harnessv1.CapabilityToolDescriptor {
		return &harnessv1.CapabilityToolDescriptor{
			Name: name, Title: title, Description: desc, InputSchemaJson: schema,
			RiskLevel: risk, ReadOnly: readOnly, ParallelSafe: readOnly, OwnerPluginId: owner,
			CrossAgent: true,
		}
	}
	exec := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC
	read := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	list := tool("vantaloom_terminal_list", "List Conversation Terminals",
		"List the interactive terminals that belong to this conversation: the terminal tabs in its side panel, which the user sees and can type into too (unlike vantaloom_exec, whose commands run on pipes). Each has an `id` for the other vantaloom_terminal_* tools, its status (running / exited / failed / lost), working directory, shell and `sharedWith` (how many other conversations use it too). `otherTerminals` counts terminals that are not this conversation's: you cannot use those; the user gives one to this conversation by dragging its tab into it. Pass optional `machine` to inspect terminals on an authorized remote machine. When the user mentions \"the terminal\" or \"my terminal\", look here.",
		`{"type":"object","properties":{`+schemaMachineOpt+`}}`, read, true)
	list.AlwaysLoad = true
	return []*harnessv1.CapabilityToolDescriptor{
		list,
		tool("vantaloom_terminal_open", "Open Conversation Terminal",
			"Open a new interactive terminal (a real PTY: TUIs, REPLs, password prompts and Ctrl+C work) in this conversation. It appears in the conversation's side panel, where the user sees it and can type too, and keeps running across turns until closed. Returns its `id` and first screen. Pass optional `machine` to open a terminal on an authorized remote machine. Prefer vantaloom_exec for one-off commands; use a terminal for interactive programs or a shell the user should be able to watch or take over.",
			`{"type":"object","properties":{"cwd":{"type":"string","description":"Working directory (inside the conversation's workspace); default the workspace root"},"shell":{"type":"string","description":"Shell id, e.g. pwsh, powershell, cmd, bash, zsh; default the machine's default shell"},"command":{"type":"string","description":"A command to run once the shell starts"},"name":{"type":"string","description":"Tab title shown to the user"},`+schemaMachineOpt+`}}`,
			exec, false),
		tool("vantaloom_terminal_read", "Read Conversation Terminal",
			"Read one of this conversation's terminals as plain text, rendered the way it looks on screen (carriage-return overwrites, erases and cursor moves applied, colours dropped). `mode`: `new` (default) = what appeared since this conversation last read it; `screen` = what is on screen now (use it for full-screen programs); `history` = all output the terminal still keeps. With `new` and `wait_ms`, waits until something new appears (or the time is up). Long text is cut to its last part, with `omittedLines` saying how much was left out.",
			`{"type":"object","properties":{"terminal_id":{"type":"string"},"mode":{"type":"string","enum":["new","screen","history"]},"wait_ms":{"type":"integer","description":"With mode new: wait up to this long (0-30000 ms) for new output"},`+schemaMachineOpt+`},"required":["terminal_id"]}`,
			read, true),
		tool("vantaloom_terminal_write", "Type Into Conversation Terminal",
			"Type into one of this conversation's terminals: `input` is sent as is (control characters allowed, e.g. \\u0003), then the named `keys`, then Enter if `submit` is true. Returns the output that appeared after the input, once it has been quiet for a moment or `wait_ms` (default 1500, max 15000) has passed — read on with vantaloom_terminal_read for anything later. The user may be using the same terminal: check its screen first when unsure.",
			`{"type":"object","properties":{"terminal_id":{"type":"string"},"input":{"type":"string","description":"Text sent verbatim"},"keys":{"type":"array","items":{"type":"string"},"description":"Keys pressed after the input: Enter, Tab, Escape, Backspace, Delete, Up, Down, Left, Right, Home, End, PageUp, PageDown, Ctrl+A ... Ctrl+Z"},"submit":{"type":"boolean","description":"Press Enter after the input and keys"},"wait_ms":{"type":"integer"},`+schemaMachineOpt+`},"required":["terminal_id"]}`,
			exec, false),
		tool("vantaloom_terminal_close", "Close Conversation Terminal",
			"End one of this conversation's terminals (its shell and everything running in it) and remove it from the side panel. A terminal other conversations also use is not closed.",
			`{"type":"object","properties":{"terminal_id":{"type":"string"},`+schemaMachineOpt+`},"required":["terminal_id"]}`,
			exec, false),
	}
}

func isTerminalTool(name string) bool {
	switch name {
	case "vantaloom_terminal_list", "vantaloom_terminal_open", "vantaloom_terminal_read", "vantaloom_terminal_write", "vantaloom_terminal_close":
		return true
	}
	return false
}

type terminalView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	ExitCode   *int32 `json:"exitCode,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	Shell      string `json:"shell,omitempty"`
	OS         string `json:"os,omitempty"`
	Command    string `json:"command,omitempty"`
	SharedWith int    `json:"sharedWith,omitempty"`
}

func viewOf(s *ptyv1.TerminalSessionInfo, conv string) terminalView {
	v := terminalView{
		ID: s.GetId(), Name: terminalDisplayName(s), Status: statusWord(s.GetStatus()),
		Cwd: s.GetCwd(), Shell: s.GetShell(), OS: s.GetOs(), Command: s.GetFirstCommand(),
		SharedWith: terminalSharedWith(s, conv),
	}
	if s.GetHasExitCode() {
		code := s.GetExitCode()
		v.ExitCode = &code
	}
	return v
}

func terminalDisplayName(s *ptyv1.TerminalSessionInfo) string {
	for _, n := range []string{s.GetName(), s.GetAutoName(), s.GetShell()} {
		if n = strings.TrimSpace(n); n != "" {
			return n
		}
	}
	return s.GetId()
}

func statusWord(st ptyv1.TerminalRunStatus) string {
	switch st {
	case ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING:
		return "running"
	case ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_EXITED:
		return "exited"
	case ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_FAILED:
		return "failed"
	case ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_LOST:
		return "lost"
	}
	return "unknown"
}

type terminalText struct {
	Terminal        terminalView `json:"terminal"`
	Mode            string       `json:"mode,omitempty"`
	Text            string       `json:"text"`
	OmittedLines    int          `json:"omittedLines,omitempty"`
	OlderOutputLost bool         `json:"olderOutputLost,omitempty"`
	AltScreen       bool         `json:"altScreen,omitempty"`
	Note            string       `json:"note,omitempty"`
}

func (c *CapabilityHandler) invokeTerminalTool(ctx context.Context, msg *harnessv1.InvokeCapabilityToolRequest, rawArgs []byte) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	errResp := func(err error) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: err.Error(), IsError: true}), nil
	}
	ok := func(v any) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
		raw, _ := json.Marshal(v)
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: string(raw)}), nil
	}
	conv := strings.TrimSpace(msg.GetConversationId())
	if conv == "" {
		return errResp(errors.New("terminal tools need a conversation"))
	}
	if c.terms == nil {
		return errResp(errors.New("terminals are not available here (no terminal daemon)"))
	}
	var p struct {
		TerminalID string   `json:"terminal_id"`
		Mode       string   `json:"mode"`
		WaitMs     int      `json:"wait_ms"`
		Input      string   `json:"input"`
		Keys       []string `json:"keys"`
		Submit     bool     `json:"submit"`
		Cwd        string   `json:"cwd"`
		Shell      string   `json:"shell"`
		Command    string   `json:"command"`
		Name       string   `json:"name"`
	}
	if err := json.Unmarshal(rawArgs, &p); err != nil {
		return errResp(err)
	}
	p.TerminalID = strings.TrimSpace(p.TerminalID)

	switch msg.GetToolName() {
	case "vantaloom_terminal_list":
		client, err := c.terms.terminalClient(ctx, false)
		if errors.Is(err, errNoDaemon) {
			return ok(map[string]any{"terminals": []terminalView{}, "otherTerminals": 0})
		}
		if err != nil {
			return errResp(err)
		}
		res, err := client.ListTerminalSessions(ctx, connect.NewRequest(&ptyv1.ListTerminalSessionsRequest{Target: localTarget()}))
		if err != nil {
			return errResp(fmt.Errorf("list terminals: %w", err))
		}
		mine, others := visibleTerminals(res.Msg.GetSessions(), conv)
		if len(mine) == 0 && others > 0 {
			probe, err := client.GetTerminalScreen(ctx, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{Target: localTarget(), SessionId: res.Msg.GetSessions()[0].GetId(), OffsetOnly: true}))
			if err != nil {
				return errResp(fmt.Errorf("list terminals: %w", err))
			}
			if err := daemonKnowsOwnership(probe.Msg); err != nil {
				return errResp(err)
			}
		}
		views := make([]terminalView, 0, len(mine))
		for _, s := range mine {
			views = append(views, viewOf(s, conv))
		}
		return ok(map[string]any{"terminals": views, "otherTerminals": others})

	case "vantaloom_terminal_open":
		if msg.GetReadOnlyMount() {
			return errResp(errors.New("terminal: target workspace mount is read-only"))
		}
		cwd, err := resolveCommandCwd(msg, p.Cwd)
		if err != nil {
			return errResp(err)
		}
		client, err := c.terms.terminalClient(ctx, true)
		if err != nil {
			return errResp(err)
		}
		defaultShell, launchEnv, err := c.preferences.launch(ctx)
		if err != nil {
			return errResp(err)
		}
		shell := strings.TrimSpace(p.Shell)
		if shell == "" {
			shell = defaultShell
		}
		res, err := client.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
			LaunchEnv:      launchEnv,
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: conv,
			Cwd:            cwd,
			Command:        strings.TrimSpace(p.Command),
			Name:           strings.TrimSpace(p.Name),
			ShellId:        shell,
			Cols:           terminalOpenCols,
			Rows:           terminalOpenRows,
		}))
		if err != nil {
			return errResp(fmt.Errorf("open a terminal: %w", err))
		}
		id := res.Msg.GetSession().GetId()
		start := res.Msg.GetWriteOffset() - min(res.Msg.GetWriteOffset(), uint64(len(res.Msg.GetInitialScreen())))
		c.waitSettled(ctx, client, id, start, 2*time.Second)
		out, err := c.renderTerminal(ctx, client, conv, id, "screen")
		if err != nil {
			return errResp(err)
		}
		return ok(out)

	case "vantaloom_terminal_read":
		mode := strings.TrimSpace(p.Mode)
		if mode == "" {
			mode = "new"
		}
		if mode != "new" && mode != "screen" && mode != "history" {
			return errResp(fmt.Errorf("mode must be new, screen or history, not %q", mode))
		}
		client, info, err := c.ownTerminal(ctx, conv, p.TerminalID)
		if err != nil {
			return errResp(err)
		}
		if mode == "new" && p.WaitMs > 0 {
			from, _ := c.cursors.get(conv, info.GetId())
			c.waitSettled(ctx, client, info.GetId(), from, time.Duration(min(p.WaitMs, 30000))*time.Millisecond)
		}
		out, err := c.renderTerminal(ctx, client, conv, info.GetId(), mode)
		if err != nil {
			return errResp(err)
		}
		return ok(out)

	case "vantaloom_terminal_write":
		if msg.GetReadOnlyMount() {
			return errResp(errors.New("terminal: target workspace mount is read-only"))
		}
		data, err := terminalInputBytes(p.Input, p.Keys, p.Submit)
		if err != nil {
			return errResp(err)
		}
		client, info, err := c.ownTerminal(ctx, conv, p.TerminalID)
		if err != nil {
			return errResp(err)
		}
		before, err := c.screenOffset(ctx, client, info.GetId())
		if err != nil {
			return errResp(err)
		}
		wr, err := client.WriteTerminalInput(ctx, connect.NewRequest(&ptyv1.WriteTerminalInputRequest{
			Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, SessionId: info.GetId(), Data: data,
		}))
		if err != nil {
			return errResp(fmt.Errorf("type into terminal %s: %w", info.GetId(), err))
		}
		if !wr.Msg.GetAccepted() {
			return errResp(fmt.Errorf("terminal %s is not running (%s): nothing was typed; the user can relaunch it, or open a new one with vantaloom_terminal_open", info.GetId(), statusWord(info.GetStatus())))
		}
		wait := 1500 * time.Millisecond
		if p.WaitMs > 0 {
			wait = time.Duration(min(max(100, p.WaitMs), 15000)) * time.Millisecond
		}
		c.waitSettled(ctx, client, info.GetId(), before, wait)
		c.cursors.set(conv, info.GetId(), before)
		out, err := c.renderTerminal(ctx, client, conv, info.GetId(), "new")
		if err != nil {
			return errResp(err)
		}
		return ok(out)

	case "vantaloom_terminal_close":
		client, info, err := c.ownTerminal(ctx, conv, p.TerminalID)
		if err != nil {
			return errResp(err)
		}
		if err := terminalCloseError(info, conv); err != nil {
			return errResp(err)
		}
		if _, err := client.CloseTerminalSession(ctx, connect.NewRequest(&ptyv1.CloseTerminalSessionRequest{
			Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, SessionId: info.GetId(),
		})); err != nil {
			return errResp(fmt.Errorf("close terminal %s: %w", info.GetId(), err))
		}
		return ok(map[string]any{"closed": info.GetId(), "terminal": viewOf(info, conv)})
	}
	return errResp(fmt.Errorf("terminal: unknown tool %s", msg.GetToolName()))
}

func localTarget() *commonv1.NodeTarget { return &commonv1.NodeTarget{NodeId: "local"} }

func (c *CapabilityHandler) ownTerminal(ctx context.Context, conv, id string) (ptyv1connect.TerminalSessionsServiceClient, *ptyv1.TerminalSessionInfo, error) {
	if id == "" {
		return nil, nil, errors.New("terminal_id is required (vantaloom_terminal_list gives this conversation's terminals)")
	}
	client, err := c.terms.terminalClient(ctx, false)
	if errors.Is(err, errNoDaemon) {
		return nil, nil, fmt.Errorf("there is no terminal %s (no terminal is open)", id)
	}
	if err != nil {
		return nil, nil, err
	}
	res, err := client.GetTerminalScreen(ctx, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{Target: localTarget(), SessionId: id, OffsetOnly: true}))
	if err != nil {
		return nil, nil, fmt.Errorf("terminal %s: %w", id, err)
	}
	if !res.Msg.GetExists() {
		return nil, nil, fmt.Errorf("there is no terminal %s (closed, or never existed; vantaloom_terminal_list gives this conversation's terminals)", id)
	}
	if err := daemonKnowsOwnership(res.Msg); err != nil {
		return nil, nil, err
	}
	info := res.Msg.GetSession()
	if err := terminalAccessError(info, conv); err != nil {
		return nil, nil, err
	}
	return client, info, nil
}

var errOldDaemon = errors.New("the running terminal daemon (vantaloom-pty) is older than terminal ownership and cannot tell whose terminals are whose: it has to be restarted (its running terminals end)")

func daemonKnowsOwnership(res *ptyv1.GetTerminalScreenResponse) error {
	if res.GetExists() && res.GetCols() == 0 {
		return errOldDaemon
	}
	return nil
}
