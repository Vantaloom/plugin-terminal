package service_test

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/terminal/service"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
)

// R12 (ledger L1 B-03): when the user stops a turn, acp-host ends the conversation's foreground commands through
// the process service. The command's call then returns what it printed so far, marked interrupted, as an error.
func TestAForegroundCommandEndedByAStopKeepsItsOutput(t *testing.T) {
	capSvc := service.NewCapabilityHandler(plugin.RuntimeEnv{})
	defer capSvc.Close()
	procs := service.NewAgentProcessHandler(capSvc)
	const conv = "conv-fg-stop"
	cmd := "ping -c 30 127.0.0.1"
	if runtime.GOOS == "windows" {
		cmd = "ping -n 30 127.0.0.1"
	}

	type result struct {
		snap  harness.ExecSnapshot
		raw   string
		isErr bool
	}
	done := make(chan result, 1)
	go func() {
		snap, raw, isErr := execSnapshot(t, capSvc, conv, `{"command":`+strconvQuote(cmd)+`,"shell_id":"sh-r12","timeout_ms":60000}`)
		done <- result{snap, raw, isErr}
	}()

	// Let it print a few lines, then end it the way acp-host does on a stop.
	deadline := time.Now().Add(20 * time.Second)
	for {
		res, err := procs.ReadAgentProcessOutput(context.Background(), connect.NewRequest(&agentprocessesv1.ReadAgentProcessOutputRequest{
			ConversationId: conv, ShellId: "sh-r12",
		}))
		if err == nil && strings.Count(res.Msg.GetOutput(), "127.0.0.1") >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the command printed nothing: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, err := procs.KillAgentProcess(context.Background(), connect.NewRequest(&agentprocessesv1.KillAgentProcessRequest{
		ConversationId: conv, ShellId: "sh-r12",
	})); err != nil {
		t.Fatal(err)
	}

	select {
	case r := <-done:
		if !r.isErr {
			t.Fatalf("an interrupted command is an error result: %s", r.raw)
		}
		if !strings.Contains(r.snap.Output, "127.0.0.1") || !strings.HasSuffix(r.snap.Output, "[terminated: command interrupted]") {
			t.Fatalf("want the output so far and the interrupt mark, got %q", r.snap.Output)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the call did not return after its process was ended")
	}
}
