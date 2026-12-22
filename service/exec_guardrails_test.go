package service_test

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/terminal/service"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
)

func execSnapshot(t *testing.T, capSvc *service.CapabilityHandler, conv, args string) (harness.ExecSnapshot, string, bool) {
	t.Helper()
	res, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: conv,
		WorkspaceRoot:  t.TempDir(),
		ToolName:       "vantaloom_exec",
		ArgumentsJson:  args,
	}))
	if err != nil {
		t.Fatalf("exec transport error: %v", err)
	}
	var snap harness.ExecSnapshot
	if err := json.Unmarshal([]byte(res.Msg.GetContentText()), &snap); err != nil {
		t.Fatalf("unmarshal exec snapshot: %v (%s)", err, res.Msg.GetContentText())
	}
	return snap, res.Msg.GetContentText(), res.Msg.GetIsError()
}

func killShell(t *testing.T, capSvc *service.CapabilityHandler, conv, shellID string) {
	t.Helper()
	res, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: conv,
		ToolName:       "vantaloom_process_kill",
		ArgumentsJson:  `{"shell_id":` + strconvQuote(shellID) + `}`,
	}))
	if err != nil || res.Msg.GetIsError() {
		t.Fatalf("kill %s: msg=%+v err=%v", shellID, res, err)
	}
}

// A foreground command still running at its time budget keeps running in the background instead of being
// killed (the agent would otherwise rerun it from scratch).
func TestForegroundTimeoutMovesToBackground(t *testing.T) {
	capSvc := service.NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	const conv = "conv-fg-timeout"

	snap, raw, isErr := execSnapshot(t, capSvc, conv, `{"command":`+strconvQuote(longSleepShellCommand())+`,"background":false,"timeout_ms":1000}`)
	if isErr {
		t.Fatalf("a foreground timeout is not an error any more: %s", raw)
	}
	if !snap.Running || !snap.Background || snap.ShellID == "" {
		t.Fatalf("want a running background shell, got %s", raw)
	}
	if !strings.Contains(snap.Output, "moved to the background as shell_id "+snap.ShellID) {
		t.Fatalf("result must tell the agent where the command went: %q", snap.Output)
	}
	killShell(t, capSvc, conv, snap.ShellID)
}

// A foreground command that would mostly wait (here a 2-minute sleep) starts in the background right away
// instead of being refused.
func TestWaitingCommandStartsInBackground(t *testing.T) {
	capSvc := service.NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	const conv = "conv-auto-bg"

	cmd := "sleep 120"
	if runtime.GOOS == "windows" {
		cmd = "Start-Sleep -Seconds 120"
	}
	snap, raw, isErr := execSnapshot(t, capSvc, conv, `{"command":`+strconvQuote(cmd)+`}`)
	if isErr || !snap.Running || !snap.Background {
		t.Fatalf("want it running in the background, got %s", raw)
	}
	if !strings.Contains(snap.Output, "started in the background as shell_id "+snap.ShellID) {
		t.Fatalf("result must say it was started in the background: %q", snap.Output)
	}
	killShell(t, capSvc, conv, snap.ShellID)
}

func TestBackgroundNotifyAfterIsRecorded(t *testing.T) {
	capSvc := service.NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	const conv = "conv-notify-after"

	snap, raw, isErr := execSnapshot(t, capSvc, conv,
		`{"command":`+strconvQuote(longSleepShellCommand())+`,"background":true,"wait_ms":150,"notify_after_ms":45000}`)
	if isErr || !snap.Running {
		t.Fatalf("background start failed: %s", raw)
	}
	if snap.NotifyAtMs <= snap.StartedAtMs || snap.NotifyAtMs-snap.StartedAtMs < 44000 {
		t.Fatalf("notify time not recorded: started=%d notifyAt=%d", snap.StartedAtMs, snap.NotifyAtMs)
	}
	killShell(t, capSvc, conv, snap.ShellID)
}
