package service

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	resourcesv1 "vantaloom.dev/proto/gen/vantaloom/resources/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
)

type fakeDaemon struct {
	ptyv1connect.UnimplementedTerminalSessionsServiceHandler
	token string
}

func (f fakeDaemon) ListTerminalProcesses(_ context.Context, req *connect.Request[ptyv1.ListTerminalProcessesRequest]) (*connect.Response[ptyv1.ListTerminalProcessesResponse], error) {
	if req.Header().Get("X-Vtl-Pty-Token") != f.token {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	return connect.NewResponse(&ptyv1.ListTerminalProcessesResponse{
		DaemonPid: 4242,
		Processes: []*ptyv1.TerminalProcess{
			{SessionId: "t1", ConversationIds: []string{"conv-a"}, Name: "dev", Pid: 777, MemberPids: []int32{777, 778}},
			{SessionId: "t2", ConversationIds: []string{"conv-a", "conv-b"}, Name: "shared", Pid: 800},
			{SessionId: "t3", Name: "mine", Pid: 900},
		},
	}), nil
}

// startFakeDaemon serves a pty daemon (h2c, like the real one) and writes its discovery file.
func startFakeDaemon(t *testing.T, dataDir string, impl ptyv1connect.TerminalSessionsServiceHandler, token string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	path, h := ptyv1connect.NewTerminalSessionsServiceHandler(impl)
	mux.Handle(path, h)
	srv := httptest.NewUnstartedServer(h2c.NewHandler(mux, &http2.Server{}))
	srv.Start()
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().(*net.TCPAddr).String()
	raw, _ := json.Marshal(ptyDiscovery{Addr: addr, Token: token, PID: 4242})
	if err := os.MkdirAll(filepath.Join(dataDir, "pty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "pty", "daemon.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProcessOwnerListsCommandsTerminalsAndTheDaemon(t *testing.T) {
	dataDir := t.TempDir()
	startFakeDaemon(t, dataDir, fakeDaemon{token: "secret"}, "secret")
	capSvc := NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	cmd := "sleep 30"
	if runtime.GOOS == "windows" {
		cmd = "Start-Sleep -Seconds 30"
	}
	if _, err := capSvc.procSup.Start(context.Background(), harness.ExecSpec{
		ConversationID: "conv-a", Command: cmd, Background: true, WaitDuration: 200 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}

	owner := NewProcessOwner(capSvc, NewGateway(dataDir, ""))
	res, err := owner.ListOwnedProcesses(context.Background(), connect.NewRequest(&resourcesv1.ListOwnedProcessesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[resourcesv1.ProcessGroupKind]*resourcesv1.OwnedProcessGroup{}
	terminals := map[string]*resourcesv1.OwnedProcessGroup{}
	for _, g := range res.Msg.Groups {
		kinds[g.Kind] = g
		if g.Kind == resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_TERMINAL {
			terminals[g.Id] = g
		}
	}
	if c := kinds[resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_COMMAND]; c == nil || c.ConversationId != "conv-a" || !c.Background || c.Label != cmd {
		t.Fatalf("command = %+v", c)
	}
	if tm := terminals["terminal:t1@conv-a"]; tm == nil || tm.ConversationId != "conv-a" || tm.RootPid != 777 || len(tm.MemberPids) != 2 {
		t.Fatalf("terminal = %+v", tm)
	}
	// A terminal shared by two conversations counts in both; a user terminal in none.
	if a, b := terminals["terminal:t2@conv-a"], terminals["terminal:t2@conv-b"]; a == nil || b == nil || a.ConversationId != "conv-a" || b.ConversationId != "conv-b" || a.RootPid != 800 || b.RootPid != 800 {
		t.Fatalf("shared terminal = %+v / %+v", a, b)
	}
	if u := terminals["terminal:t3"]; u == nil || u.ConversationId != "" || len(terminals) != 4 {
		t.Fatalf("user terminal = %+v, all %v", u, terminals)
	}
	if d := kinds[resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_SERVICE]; d == nil || d.RootPid != 4242 {
		t.Fatalf("daemon = %+v", d)
	}
	if len(res.Msg.Problems) != 0 {
		t.Fatalf("problems: %v", res.Msg.Problems)
	}
}

// An older daemon without the listing: the terminals are reported as a problem (not as "no terminals"); the daemon
// itself is still Vantaloom's own process.
func TestProcessOwnerSaysWhenTheDaemonCannotListTerminals(t *testing.T) {
	dataDir := t.TempDir()
	startFakeDaemon(t, dataDir, ptyv1connect.UnimplementedTerminalSessionsServiceHandler{}, "")
	capSvc := NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	res, err := NewProcessOwner(capSvc, NewGateway(dataDir, "")).ListOwnedProcesses(context.Background(), connect.NewRequest(&resourcesv1.ListOwnedProcessesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.Problems) != 1 || len(res.Msg.Groups) != 1 || res.Msg.Groups[0].RootPid != 4242 {
		t.Fatalf("got %+v", res.Msg)
	}
}

// No daemon running: none is started, no terminals, no problem.
func TestProcessOwnerDoesNotStartTheDaemon(t *testing.T) {
	capSvc := NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	res, err := NewProcessOwner(capSvc, NewGateway(t.TempDir(), "")).ListOwnedProcesses(context.Background(), connect.NewRequest(&resourcesv1.ListOwnedProcessesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.Groups) != 0 || len(res.Msg.Problems) != 0 {
		t.Fatalf("got %+v", res.Msg)
	}
}

type closingDaemon struct {
	fakeDaemon
	closed chan string
}

func (c closingDaemon) CloseTerminalSession(_ context.Context, req *connect.Request[ptyv1.CloseTerminalSessionRequest]) (*connect.Response[ptyv1.CloseTerminalSessionResponse], error) {
	if req.Header().Get("X-Vtl-Pty-Token") != c.token {
		return nil, connect.NewError(connect.CodeUnauthenticated, nil)
	}
	c.closed <- req.Msg.GetSessionId()
	return connect.NewResponse(&ptyv1.CloseTerminalSessionResponse{}), nil
}

// L72 end task: a command is killed, a terminal is closed in the daemon (whichever conversation's row it came from), the
// daemon itself is not ended, an unknown group is not found.
func TestProcessOwnerEndsCommandsAndTerminals(t *testing.T) {
	dataDir := t.TempDir()
	closed := make(chan string, 1)
	startFakeDaemon(t, dataDir, closingDaemon{fakeDaemon: fakeDaemon{token: "secret"}, closed: closed}, "secret")
	capSvc := NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	cmd := "sleep 30"
	if runtime.GOOS == "windows" {
		cmd = "Start-Sleep -Seconds 30"
	}
	snap, err := capSvc.procSup.Start(context.Background(), harness.ExecSpec{
		ConversationID: "conv-a", Command: cmd, Background: true, WaitDuration: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := NewProcessOwner(capSvc, NewGateway(dataDir, ""))
	end := func(id string) error {
		_, err := owner.EndOwnedProcessGroup(context.Background(), connect.NewRequest(&resourcesv1.EndOwnedProcessGroupRequest{GroupId: id}))
		return err
	}

	if err := end("command:" + snap.ShellID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := capSvc.procSup.WaitForExit(ctx, snap.ShellID); err != nil {
		t.Fatalf("the command did not end: %v", err)
	}
	if err := end("terminal:t2@conv-b"); err != nil {
		t.Fatal(err)
	}
	if got := <-closed; got != "t2" {
		t.Fatalf("closed %q", got)
	}
	if err := end("pty-daemon"); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("the daemon: %v", err)
	}
	if err := end("command:nope"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unknown command: %v", err)
	}
	if err := end("what"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unknown group: %v", err)
	}
}
