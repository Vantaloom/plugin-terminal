package service

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	"vantaloom.dev/sdk/go/plugin"
)

// fakePty is an in-memory pty daemon: each terminal is a prompt that echoes what is typed and answers `echo X`.
type fakePty struct {
	ptyv1connect.UnimplementedTerminalSessionsServiceHandler
	token string

	mu       sync.Mutex
	order    []string
	terms    map[string]*fakeTerm
	seq      int
	creates  []*ptyv1.CreateTerminalSessionRequest
	unauthed int
}

type fakeTerm struct {
	info *ptyv1.TerminalSessionInfo
	out  []byte
	line []byte
}

func newFakePty(token string) *fakePty { return &fakePty{token: token, terms: map[string]*fakeTerm{}} }

func (f *fakePty) add(id string, status ptyv1.TerminalRunStatus, convs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.order = append(f.order, id)
	f.terms[id] = &fakeTerm{info: &ptyv1.TerminalSessionInfo{Id: id, ConversationIds: convs, Shell: "pwsh", Status: status}, out: []byte("PS> ")}
}

func (f *fakePty) setOwners(id string, convs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terms[id].info.ConversationIds = convs
}

func (f *fakePty) authed(h interface{ Get(string) string }) bool {
	if h.Get("X-Vtl-Pty-Token") == f.token {
		return true
	}
	f.unauthed++
	return false
}

func (f *fakePty) ListTerminalSessions(_ context.Context, req *connect.Request[ptyv1.ListTerminalSessionsRequest]) (*connect.Response[ptyv1.ListTerminalSessionsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.authed(req.Header()) {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	out := &ptyv1.ListTerminalSessionsResponse{}
	for _, id := range f.order {
		out.Sessions = append(out.Sessions, f.terms[id].info.CloneVT())
	}
	return connect.NewResponse(out), nil
}

func (f *fakePty) CreateTerminalSession(_ context.Context, req *connect.Request[ptyv1.CreateTerminalSessionRequest]) (*connect.Response[ptyv1.CreateTerminalSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.authed(req.Header()) {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	f.seq++
	f.creates = append(f.creates, req.Msg.CloneVT())
	id := fmt.Sprintf("term-%d", f.seq)
	var convs []string
	if req.Msg.ConversationId != "" {
		convs = []string{req.Msg.ConversationId}
	}
	t := &fakeTerm{
		info: &ptyv1.TerminalSessionInfo{Id: id, ConversationIds: convs, Name: req.Msg.Name, Cwd: req.Msg.Cwd, Shell: "pwsh", Status: ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING},
		out:  []byte("Welcome\r\nPS> "),
	}
	f.order = append(f.order, id)
	f.terms[id] = t
	return connect.NewResponse(&ptyv1.CreateTerminalSessionResponse{Session: t.info.CloneVT(), InitialScreen: slices.Clone(t.out), WriteOffset: uint64(len(t.out))}), nil
}

func (f *fakePty) GetTerminalScreen(_ context.Context, req *connect.Request[ptyv1.GetTerminalScreenRequest]) (*connect.Response[ptyv1.GetTerminalScreenResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.authed(req.Header()) {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	t, ok := f.terms[req.Msg.SessionId]
	if !ok {
		return connect.NewResponse(&ptyv1.GetTerminalScreenResponse{}), nil
	}
	res := &ptyv1.GetTerminalScreenResponse{Exists: true, Session: t.info.CloneVT(), WriteOffset: uint64(len(t.out)), Cols: 80, Rows: 24}
	if !req.Msg.OffsetOnly {
		res.Screen = slices.Clone(t.out)
	}
	return connect.NewResponse(res), nil
}

func (f *fakePty) WriteTerminalInput(_ context.Context, req *connect.Request[ptyv1.WriteTerminalInputRequest]) (*connect.Response[ptyv1.WriteTerminalInputResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.authed(req.Header()) {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	t, ok := f.terms[req.Msg.SessionId]
	if !ok || t.info.Status != ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING {
		return connect.NewResponse(&ptyv1.WriteTerminalInputResponse{Accepted: false}), nil
	}
	for _, b := range req.Msg.Data {
		switch b {
		case '\r':
			line := string(t.line)
			t.line = t.line[:0]
			t.out = append(t.out, "\r\n"...)
			if rest, ok := strings.CutPrefix(line, "echo "); ok {
				t.out = append(t.out, rest+"\r\n"...)
			}
			t.out = append(t.out, "PS> "...)
		case 0x03:
			t.line = t.line[:0]
			t.out = append(t.out, "^C\r\nPS> "...)
		default:
			t.line = append(t.line, b)
			t.out = append(t.out, b)
		}
	}
	return connect.NewResponse(&ptyv1.WriteTerminalInputResponse{Accepted: true}), nil
}

func (f *fakePty) CloseTerminalSession(_ context.Context, req *connect.Request[ptyv1.CloseTerminalSessionRequest]) (*connect.Response[ptyv1.CloseTerminalSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.authed(req.Header()) {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	if _, ok := f.terms[req.Msg.SessionId]; !ok {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	delete(f.terms, req.Msg.SessionId)
	f.order = slices.DeleteFunc(f.order, func(id string) bool { return id == req.Msg.SessionId })
	return connect.NewResponse(&ptyv1.CloseTerminalSessionResponse{}), nil
}

type toolCaller struct {
	t   *testing.T
	cap *CapabilityHandler
	ws  string
}

func (c toolCaller) call(conv, tool string, args any) (string, bool) {
	c.t.Helper()
	raw, _ := json.Marshal(args)
	res, err := c.cap.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: conv, ToolName: tool, ArgumentsJson: string(raw), WorkspaceRoot: c.ws, WorkspaceRoots: []string{c.ws},
	}))
	if err != nil {
		c.t.Fatalf("%s: transport error %v", tool, err)
	}
	return res.Msg.GetContentText(), res.Msg.GetIsError()
}

func (c toolCaller) ok(conv, tool string, args any, into any) {
	c.t.Helper()
	text, isErr := c.call(conv, tool, args)
	if isErr {
		c.t.Fatalf("%s: %s", tool, text)
	}
	if into != nil {
		if err := json.Unmarshal([]byte(text), into); err != nil {
			c.t.Fatalf("%s: %v in %s", tool, err, text)
		}
	}
}

func (c toolCaller) refused(conv, tool string, args any, mention string) {
	c.t.Helper()
	text, isErr := c.call(conv, tool, args)
	if !isErr || !strings.Contains(text, mention) {
		c.t.Fatalf("%s: want a refusal mentioning %q, got isErr=%v %s", tool, mention, isErr, text)
	}
}

func newToolCaller(t *testing.T, impl ptyv1connect.TerminalSessionsServiceHandler, token string) toolCaller {
	dataDir := t.TempDir()
	startFakeDaemon(t, dataDir, impl, token)
	capSvc := NewCapabilityHandler(plugin.RuntimeEnv{})
	t.Cleanup(capSvc.Close)
	capSvc.UseTerminals(NewGateway(dataDir, ""))
	return toolCaller{t: t, cap: capSvc, ws: t.TempDir()}
}

func TestTerminalToolsListOpenReadWriteClose(t *testing.T) {
	pty := newFakePty("secret")
	pty.add("term-user", ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING)
	pty.add("term-other", ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING, "conv-b")
	pty.add("term-shared", ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING, "conv-b", "conv-a")
	pty.add("term-dead", ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_EXITED, "conv-a")
	tc := newToolCaller(t, pty, pty.token)

	var listed struct {
		Terminals      []terminalView `json:"terminals"`
		OtherTerminals int            `json:"otherTerminals"`
	}
	tc.ok("conv-a", "vantaloom_terminal_list", map[string]any{}, &listed)
	if len(listed.Terminals) != 2 || listed.Terminals[0].ID != "term-shared" || listed.Terminals[0].SharedWith != 1 ||
		listed.Terminals[1].Status != "exited" || listed.OtherTerminals != 2 {
		t.Fatalf("list: %+v", listed)
	}

	// Open: belongs to the conversation, starts in its workspace, comes back with its first screen.
	var opened terminalText
	tc.ok("conv-a", "vantaloom_terminal_open", map[string]any{"name": "dev", "shell": "pwsh"}, &opened)
	id := opened.Terminal.ID
	if id == "" || opened.Terminal.Name != "dev" || !strings.Contains(opened.Text, "Welcome") {
		t.Fatalf("open: %+v", opened)
	}
	pty.mu.Lock()
	created := pty.creates[0]
	pty.mu.Unlock()
	if created.ConversationId != "conv-a" || !strings.EqualFold(filepath.Clean(created.Cwd), filepath.Clean(tc.ws)) || created.ShellId != "pwsh" {
		t.Fatalf("created with %+v", created)
	}

	// Write: the answer is what appeared after the input.
	var wrote terminalText
	tc.ok("conv-a", "vantaloom_terminal_write", map[string]any{"terminal_id": id, "input": "echo hello", "submit": true, "wait_ms": 2000}, &wrote)
	if wrote.Text != "PS> echo hello\nhello\nPS>" {
		t.Fatalf("write: %q", wrote.Text)
	}
	// Read new: nothing since the write but the prompt; read screen: the whole screen.
	var read terminalText
	tc.ok("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": id}, &read)
	if read.Text != "PS>" || read.Mode != "new" {
		t.Fatalf("read new: %+v", read)
	}
	tc.ok("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": id, "mode": "screen"}, &read)
	if read.Text != "Welcome\nPS> echo hello\nhello\nPS>" {
		t.Fatalf("read screen: %q", read.Text)
	}
	tc.ok("conv-a", "vantaloom_terminal_write", map[string]any{"terminal_id": id, "keys": []string{"Ctrl+C"}, "wait_ms": 2000}, &wrote)
	if !strings.Contains(wrote.Text, "^C") {
		t.Fatalf("ctrl+c: %q", wrote.Text)
	}

	// A shared terminal: usable, not closable.
	tc.ok("conv-a", "vantaloom_terminal_write", map[string]any{"terminal_id": "term-shared", "input": "echo hi", "submit": true, "wait_ms": 2000}, &wrote)
	tc.refused("conv-a", "vantaloom_terminal_close", map[string]any{"terminal_id": "term-shared"}, "other conversation")
	// Not this conversation's: refused, whatever the tool.
	tc.refused("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": "term-user"}, "user's own terminal")
	tc.refused("conv-a", "vantaloom_terminal_write", map[string]any{"terminal_id": "term-other", "input": "x"}, "other conversations")
	tc.refused("conv-a", "vantaloom_terminal_close", map[string]any{"terminal_id": "term-other"}, "other conversations")
	tc.refused("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": "term-nope"}, "no terminal term-nope")
	// Not running: nothing typed, said so.
	tc.refused("conv-a", "vantaloom_terminal_write", map[string]any{"terminal_id": "term-dead", "input": "x"}, "not running")

	// The user drags it out of the folder (a user terminal now): the agent can no longer touch it.
	pty.setOwners(id)
	tc.refused("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": id}, "user's own terminal")
	pty.setOwners(id, "conv-a")

	tc.ok("conv-a", "vantaloom_terminal_close", map[string]any{"terminal_id": id}, nil)
	tc.refused("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": id}, "no terminal")

	if pty.unauthed != 0 {
		t.Fatalf("%d calls reached the daemon without its token", pty.unauthed)
	}
	if _, isErr := tc.call("", "vantaloom_terminal_list", map[string]any{}); !isErr {
		t.Fatal("no conversation: refused")
	}
}

// No daemon running: no terminals (none is started just to list).
func TestTerminalToolsWithoutADaemon(t *testing.T) {
	capSvc := NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	capSvc.UseTerminals(NewGateway(t.TempDir(), ""))
	tc := toolCaller{t: t, cap: capSvc, ws: t.TempDir()}
	var listed struct {
		Terminals []terminalView `json:"terminals"`
	}
	tc.ok("conv-a", "vantaloom_terminal_list", map[string]any{}, &listed)
	if len(listed.Terminals) != 0 {
		t.Fatalf("listed %v", listed)
	}
	tc.refused("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": "term-1"}, "no terminal")
}

// The tools are offered to every agent (cross-agent: no agent has them natively).
func TestTerminalToolsAreCrossAgent(t *testing.T) {
	capSvc := NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	res, err := capSvc.DescribeCapabilities(context.Background(), connect.NewRequest(&harnessv1.DescribeCapabilitiesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, td := range res.Msg.Tools {
		if strings.HasPrefix(td.Name, "vantaloom_terminal_") {
			found++
			if !td.CrossAgent || !json.Valid([]byte(td.InputSchemaJson)) {
				t.Errorf("%s: crossAgent %v, schema %s", td.Name, td.CrossAgent, td.InputSchemaJson)
			}
		}
	}
	if found != 5 {
		t.Fatalf("%d terminal tools", found)
	}
}

// A daemon older than terminal ownership (it outlives kernel updates) reports no owners: the tools say so instead of
// calling every terminal "the user's own".
func TestTerminalToolsNameAnOldDaemon(t *testing.T) {
	pty := &oldFakePty{fakePty: newFakePty("tok")}
	pty.add("term-1", ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING)
	tc := newToolCaller(t, pty, "tok")
	tc.refused("conv-a", "vantaloom_terminal_list", map[string]any{}, "restarted")
	tc.refused("conv-a", "vantaloom_terminal_read", map[string]any{"terminal_id": "term-1"}, "restarted")
}

type oldFakePty struct{ *fakePty }

func (f *oldFakePty) GetTerminalScreen(ctx context.Context, req *connect.Request[ptyv1.GetTerminalScreenRequest]) (*connect.Response[ptyv1.GetTerminalScreenResponse], error) {
	res, err := f.fakePty.GetTerminalScreen(ctx, req)
	if err == nil {
		res.Msg.Cols, res.Msg.Rows = 0, 0
	}
	return res, err
}
