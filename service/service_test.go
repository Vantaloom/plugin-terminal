package service_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/terminal/service"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
)

func printPwdShellCommand() string {
	if runtime.GOOS == "windows" {
		return "(Get-Location).Path"
	}
	return "pwd"
}

func longSleepShellCommand() string {
	if runtime.GOOS == "windows" {
		return "Start-Sleep -Seconds 30"
	}
	return "sleep 30"
}

func TestTerminalExecUnboundConversationTempDirIsolation(t *testing.T) {
	capSvc := service.NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()

	ctx := context.Background()
	procCwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}

	// 1. Empty conversation_id + no workspace roots + no cwd -> isolated `<TempDir>/vantaloom-unbound-ws/anonymous`
	anonRes, err := capSvc.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ToolName:      "vantaloom_exec",
		ArgumentsJson: `{"command":` + strconvQuote(printPwdShellCommand()) + `}`,
	}))
	if err != nil {
		t.Fatalf("InvokeCapabilityTool anonymous exec RPC error: %v", err)
	}
	if anonRes.Msg.GetIsError() {
		t.Fatalf("anonymous exec returned IsError=true: %s", anonRes.Msg.GetContentText())
	}
	var anonSnap harness.ExecSnapshot
	if err := json.Unmarshal([]byte(anonRes.Msg.GetContentText()), &anonSnap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	gotAnonDir := strings.TrimSpace(anonSnap.Output)
	wantAnonDir := filepath.Join(os.TempDir(), "vantaloom-unbound-ws", "anonymous")
	if !sameRealPath(t, gotAnonDir, wantAnonDir) {
		t.Fatalf("expected anonymous unbound CWD %q, got %q", wantAnonDir, gotAnonDir)
	}
	if sameRealPath(t, gotAnonDir, procCwd) {
		t.Fatalf("SECURITY FAILURE: unbound shell inherited terminal process CWD %q", procCwd)
	}

	// 2. Named unbound conversation_id -> isolated `<TempDir>/vantaloom-unbound-ws/<convID>`
	convRes, err := capSvc.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-unbound-42",
		ToolName:       "vantaloom_exec",
		ArgumentsJson:  `{"command":` + strconvQuote(printPwdShellCommand()) + `}`,
	}))
	if err != nil || convRes.Msg.GetIsError() {
		t.Fatalf("named unbound exec failed: msg=%+v err=%v", convRes, err)
	}
	var convSnap harness.ExecSnapshot
	if err := json.Unmarshal([]byte(convRes.Msg.GetContentText()), &convSnap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	gotConvDir := strings.TrimSpace(convSnap.Output)
	wantConvDir := filepath.Join(os.TempDir(), "vantaloom-unbound-ws", "conv-unbound-42")
	if !sameRealPath(t, gotConvDir, wantConvDir) {
		t.Fatalf("expected conversation unbound CWD %q, got %q", wantConvDir, gotConvDir)
	}

	// 3. Traversal/reserved conversation_id is sanitized strictly inside `vantaloom-unbound-ws`
	malDir, err := service.EnsureUnboundWorkspaceDir("../../CON/../../evil")
	if err != nil {
		t.Fatalf("EnsureUnboundWorkspaceDir failed: %v", err)
	}
	baseUnbound := filepath.Join(os.TempDir(), "vantaloom-unbound-ws")
	rel, rErr := filepath.Rel(baseUnbound, malDir)
	if rErr != nil || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
		t.Fatalf("SECURITY FAILURE: malicious conversation_id escaped base dir: %q (rel=%q)", malDir, rel)
	}
}

func TestTerminalProcessKillRejectsUnknownShellIDAndKillsRealShell(t *testing.T) {
	capSvc := service.NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	ctx := context.Background()

	// 1. Unknown shell_id MUST return IsError=true instead of fabricating `{"killed": true}`!
	killUnknown, err := capSvc.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ToolName:      "vantaloom_process_kill",
		ArgumentsJson: `{"shell_id":"sh-non-existent-999"}`,
	}))
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if !killUnknown.Msg.GetIsError() {
		t.Fatalf("expected IsError=true for unknown shell_id, got ContentText=%s", killUnknown.Msg.GetContentText())
	}
	if strings.Contains(killUnknown.Msg.GetContentText(), `"killed":true`) {
		t.Fatalf("fabricated killed:true returned for unknown shell_id: %s", killUnknown.Msg.GetContentText())
	}

	// 2. Start a real background process and terminate it cleanly via `vantaloom_process_kill`
	startRes, err := capSvc.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-bg-kill",
		WorkspaceRoot:  t.TempDir(),
		ToolName:       "vantaloom_exec",
		ArgumentsJson:  `{"command":` + strconvQuote(longSleepShellCommand()) + `,"wait_ms":150}`,
	}))
	if err != nil || startRes.Msg.GetIsError() {
		t.Fatalf("failed to start background command: msg=%+v err=%v", startRes, err)
	}
	var startSnap harness.ExecSnapshot
	if err := json.Unmarshal([]byte(startRes.Msg.GetContentText()), &startSnap); err != nil {
		t.Fatalf("unmarshal start snapshot: %v", err)
	}
	if startSnap.ShellID == "" {
		t.Fatalf("expected non-empty shellId")
	}

	killReal, err := capSvc.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-bg-kill",
		ToolName:       "vantaloom_process_kill",
		ArgumentsJson:  `{"shell_id":` + strconvQuote(startSnap.ShellID) + `}`,
	}))
	if err != nil || killReal.Msg.GetIsError() {
		t.Fatalf("expected valid background shell kill to succeed, got msg=%+v err=%v", killReal, err)
	}
}

func strconvQuote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func sameRealPath(t *testing.T, a, b string) bool {
	t.Helper()
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
