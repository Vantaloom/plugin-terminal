package daemon_test

import (
	"context"
	"os"
	"runtime"
	"slices"
	"testing"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/terminal/daemon"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

// A running terminal is listed with its conversation and its shell's pid (on Windows also the shell's job members);
// a closed one is not. The daemon reports its own pid (resource usage counts it as Vantaloom itself).
func TestListTerminalProcessesReportsRunningShells(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, err := daemon.New(ctx, t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	shellID := "cmd"
	if runtime.GOOS != "windows" {
		shellID = "sh"
	}
	created, err := d.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
		ConversationId: "conv-res", ShellId: shellID, Name: "构建", Cols: 80, Rows: 24,
	}))
	if err != nil {
		t.Fatal(err)
	}
	sid := created.Msg.Session.Id

	res, err := d.ListTerminalProcesses(ctx, connect.NewRequest(&ptyv1.ListTerminalProcessesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.DaemonPid != int32(os.Getpid()) || len(res.Msg.Processes) != 1 {
		t.Fatalf("got %+v", res.Msg)
	}
	p := res.Msg.Processes[0]
	if p.SessionId != sid || !slices.Equal(p.ConversationIds, []string{"conv-res"}) || p.Name != "构建" || p.Pid <= 0 {
		t.Fatalf("terminal = %+v", p)
	}
	if runtime.GOOS == "windows" && !slices.Contains(p.MemberPids, p.Pid) {
		t.Fatalf("the shell's job lists the shell: %v", p.MemberPids)
	}

	if _, err := d.CloseTerminalSession(ctx, connect.NewRequest(&ptyv1.CloseTerminalSessionRequest{SessionId: sid})); err != nil {
		t.Fatal(err)
	}
	res, err = d.ListTerminalProcesses(ctx, connect.NewRequest(&ptyv1.ListTerminalProcessesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.Processes) != 0 {
		t.Fatalf("a closed terminal is still listed: %+v", res.Msg.Processes)
	}
}
