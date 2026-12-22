package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/sdk/go/fsutil"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
)

// SanitizeConversationID maps an arbitrary conversation ID to a single safe directory leaf name,
// returning `"anonymous"` when `convID` is empty or contains no safe characters.
func SanitizeConversationID(convID string) string {
	trimmed := strings.TrimSpace(convID)
	if trimmed == "" {
		return "anonymous"
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), 64))
	for i := 0; i < len(trimmed) && b.Len() < 64; i++ {
		ch := trimmed[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	cand := strings.Trim(b.String(), "._ ")
	if cand == "" || fsutil.ValidateLeafName(cand) != nil {
		return "anonymous"
	}
	return cand
}

// EnsureUnboundWorkspaceDir creates and returns the isolated empty scratch directory
// `<os.TempDir()>/vantaloom-unbound-ws/<sanitize(convID)>` (`0o700`) so unbound shells never inherit process CWD.
func EnsureUnboundWorkspaceDir(convID string) (string, error) {
	leaf := SanitizeConversationID(convID)
	baseDir := filepath.Join(os.TempDir(), "vantaloom-unbound-ws")
	isoDir := filepath.Join(baseDir, leaf)
	rel, err := filepath.Rel(baseDir, isoDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("terminal: invalid unbound workspace directory path")
	}
	if err := os.MkdirAll(isoDir, 0o700); err != nil {
		return "", fmt.Errorf("terminal: create isolated unbound workspace dir: %w", err)
	}
	return isoDir, nil
}

// CapabilityHandler implements `harnessv1connect.HarnessCapabilityServiceHandler` for `builtin.terminal-sessions`,
// providing Devin-grade supervised process tools (`vantaloom_exec`, `vantaloom_process_output`,
// `vantaloom_process_input`, `vantaloom_process_kill`) on an equal-rights footing with `.vtlx` market plugins.
type CapabilityHandler struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
	env         plugin.RuntimeEnv
	local       *harness.ProcessSupervisor
	procSup     commandSupervisor
	resident    *harness.CommandClient
	waker       *processWaker
	history     *commandHistory
	host        acp_hostv1connect.AcpHostServiceClient
	book        *backgroundBook
	preferences *TerminalPreferences
	terms       terminalDaemon
	cursors     readCursors
}

// UseTerminals gives the agent terminal tools (terminal_tools.go) the pty daemon.
func (c *CapabilityHandler) UseTerminals(gw *Gateway) {
	c.terms = gw
}

func NewCapabilityHandler(env plugin.RuntimeEnv) *CapabilityHandler {
	c := &CapabilityHandler{
		env:   env,
		local: harness.NewProcessSupervisor(),
	}
	c.procSup = c.local
	if env.KernelURL != "" {
		c.host = acp_hostv1connect.NewAcpHostServiceClient(env.CapabilityClient("acp-host"), env.KernelURL)
		c.waker = newProcessWaker(c.host, env.EffectiveNodeID())
		c.local.SetEventHandler(c.waker.handle)
		if book, err := openBackgroundBook(env.DataDir); err != nil {
			log.Printf("[terminal] background ledger unavailable, a restart will not be reported: %v", err)
		} else {
			c.book = book
		}
		c.history = &commandHistory{
			client: session_filesv1connect.NewFileHistoryServiceClient(env.CapabilityClient("session.file-history"), env.KernelURL),
		}
	}
	return c
}

// BindProcessWakerForTest attaches a processWaker backed by host for unit tests without a full kernel.
func (c *CapabilityHandler) BindProcessWakerForTest(host acp_hostv1connect.AcpHostServiceClient) {
	c.host = host
	c.waker = newProcessWaker(host, c.env.EffectiveNodeID())
	c.local.SetEventHandler(c.waker.handle)
}

func (c *CapabilityHandler) Close() {
	c.local.CloseAll()
}

func workspaceRootsOf(msg *harnessv1.InvokeCapabilityToolRequest) []string {
	var roots []string
	for _, r := range msg.GetWorkspaceRoots() {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			roots = append(roots, trimmed)
		}
	}
	return roots
}

func resolveCommandCwd(msg *harnessv1.InvokeCapabilityToolRequest, rawCwd string) (string, error) {
	roots := workspaceRootsOf(msg)
	root := strings.TrimSpace(msg.GetWorkspaceRoot())
	if root == "" && len(roots) > 0 {
		root = roots[0]
	}
	if rawCwd = strings.TrimSpace(rawCwd); rawCwd != "" {
		return harness.ResolveSafePath(rawCwd, root, roots)
	}
	if root == "" && len(roots) == 0 {
		return EnsureUnboundWorkspaceDir(msg.GetConversationId())
	}
	return root, nil
}

func (c *CapabilityHandler) acquireLease(key string) func() {
	if rel := c.env.AcquireLease(key); rel != nil {
		return rel
	}
	return func() {}
}

const schemaMachineOpt = `"machine":{"type":"string","description":"Optional authorized remote machine ID to execute on (omit for this session's machine)"}`

func (c *CapabilityHandler) DescribeCapabilities(
	_ context.Context,
	_ *connect.Request[harnessv1.DescribeCapabilitiesRequest],
) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	const owner = "builtin.terminal-sessions"
	tools := []*harnessv1.CapabilityToolDescriptor{
		{
			Name:            "vantaloom_exec",
			Title:           "Execute Supervised Command",
			Description:     "Run a foreground or background command inside a non-breakaway OS JobObject / process group with Head+Tail bounded output and incremental `nextOffset` cursor. Leave `background: false` (default) for normal foreground commands (waits up to `timeout_ms`; one still running then is moved to the background with its `shellId` instead of being killed; a command that mostly waits (long sleep, `tail -f`, polling loop) starts in the background directly; a foreground command is stopped if the turn is interrupted); set `background: true` for long-running servers/watchers/daemons (returns `shellId` with `running: true` after `wait_ms` and keeps running across turns until stopped with `vantaloom_process_kill`). When a background command exits you are told — at your next step, or woken up if your turn has ended — so when you have nothing else to do while it runs, end your turn instead of polling `vantaloom_process_output` or sleeping. `output` interleaves stdout and stderr in arrival order; when the command wrote to stderr, `stderr` repeats just that part. Standard input is a pipe, not a terminal: interactive prompts that need a console (PowerShell `Read-Host`, password prompts, TUIs) fail, so prefer non-interactive flags, or line-based readers fed through `vantaloom_process_input`. Pass optional `machine` to run on an authorized remote machine. Use dedicated file/search tools (`vantaloom_read_file`, `vantaloom_edit_file`, `vantaloom_glob`, `vantaloom_grep`) instead of shell `cat`/`sed`/`find`/`grep` (they also return paths and text reliably). " + harness.CommandShellHint(),
			InputSchemaJson: `{"type":"object","properties":{"command":{"type":"string"},"purpose":{"type":"string","description":"What this command is for, in the user's language, at most 20 characters (e.g. 安装依赖 / Run unit tests). Shown to the user instead of the raw command line. Optional but strongly recommended."},"cwd":{"type":"string"},"background":{"type":"boolean","description":"Set true for long-running background servers/daemons/watchers; leave false (default) for foreground commands"},"timeout_ms":{"type":"integer","description":"Foreground time budget in ms (default 60000, max 300000). A foreground command still running at the budget is moved to the background, not killed: you get its shell_id and the output so far."},"shell_id":{"type":"string"},"wait_ms":{"type":"integer","description":"Initial startup capture window in ms when background=true (default 1200)"},"notify_after_ms":{"type":"integer","description":"Background commands: if still running after this many ms you get one progress report (output so far) at your next step or with the user's next message; the process keeps running. Use it for builds, test suites, downloads."},` + schemaMachineOpt + `},"required":["command"]}`,
			RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
			ReadOnly:        false,
			ParallelSafe:    false,
			SupersedeOrder:  0,
			OwnerPluginId:   owner,
			AlwaysLoad:      true,
		},
		{
			Name:            "vantaloom_process_output",
			Title:           "Read Background Process Output",
			Description:     "Read incremental output from a background `shell_id` starting at `from_offset` (pass the previous `nextOffset`). `wait_ms` is an upper bound, not a fixed delay: the call returns as soon as new output arrives or the process exits.",
			InputSchemaJson: `{"type":"object","properties":{"shell_id":{"type":"string"},"from_offset":{"type":"integer"},"wait_ms":{"type":"integer","description":"Optional reactive wait duration in ms (0-30000)"},` + schemaMachineOpt + `},"required":["shell_id"]}`,
			RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
			ReadOnly:        true,
			ParallelSafe:    true,
			SupersedeOrder:  0,
			OwnerPluginId:   owner,
			AlwaysLoad:      true,
		},
		{
			Name:            "vantaloom_process_input",
			Title:           "Send Stdin to Background Process",
			Description:     "Write input to a running `shell_id`'s standard input (end it with a newline to submit a line; `close_stdin` sends EOF). Returns only the output the process produced after this input, waiting up to `wait_ms` (default 1000) for it to start arriving; call `vantaloom_process_output` with the returned `nextOffset` for anything later.",
			InputSchemaJson: `{"type":"object","properties":{"shell_id":{"type":"string"},"input":{"type":"string"},"close_stdin":{"type":"boolean"},"wait_ms":{"type":"integer"},` + schemaMachineOpt + `},"required":["shell_id"]}`,
			RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
			ReadOnly:        false,
			ParallelSafe:    false,
			SupersedeOrder:  0,
			OwnerPluginId:   owner,
			AlwaysLoad:      true,
		},
		{
			Name:            "vantaloom_process_kill",
			Title:           "Terminate Background Process",
			Description:     "Stop a running `shell_id` and its entire descendant process tree. The result has `killed: true`; its `exitCode` is then the forced-termination code of the platform, not a failure of the program.",
			InputSchemaJson: `{"type":"object","properties":{"shell_id":{"type":"string"},` + schemaMachineOpt + `},"required":["shell_id"]}`,
			RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
			ReadOnly:        false,
			ParallelSafe:    false,
			SupersedeOrder:  0,
			OwnerPluginId:   owner,
			AlwaysLoad:      true,
		},
	}
	tools = append(tools, remoteExecToolDescriptors(owner)...)
	tools = append(tools, terminalToolDescriptors(owner)...)
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId:      owner,
		PluginVersion: "3.2.0",
		Tools:         tools,
	}), nil
}
