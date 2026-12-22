package service

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

type fakeCrossNodeHost struct {
	acp_hostv1connect.AcpHostServiceClient
	mu    sync.Mutex
	wakes []capturedWake
}

type capturedWake struct {
	ctxTargetNode string
	req           *acphostv1.WakeConversationRequest
}

func (f *fakeCrossNodeHost) WakeConversation(ctx context.Context, req *connect.Request[acphostv1.WakeConversationRequest]) (*connect.Response[acphostv1.WakeConversationResponse], error) {
	f.mu.Lock()
	f.wakes = append(f.wakes, capturedWake{
		ctxTargetNode: node.TargetNodeFrom(ctx),
		req:           req.Msg,
	})
	f.mu.Unlock()
	return connect.NewResponse(&acphostv1.WakeConversationResponse{Delivery: "woke"}), nil
}

// L96 SH-6: when a background command started by a remote home conversation exits on targetNode, processWaker
// routes WakeConversation back to CallerNodeID via node.WithTargetNode and prefixes `<selfNodeID>::<shellID>`.
func TestL96CrossMachineProcessWakeRoutesToCallerNode(t *testing.T) {
	host := &fakeCrossNodeHost{}
	waker := newProcessWaker(host, "node-gpu-target")

	waker.noteCallerNode("sh-42", "node-home-caller")
	zero := 0
	now := time.Now().UnixMilli()
	waker.handle(harness.ProcessEvent{
		Kind:           "exited",
		ConversationID: "conv-home-1",
		Snapshot: harness.ExecSnapshot{
			ShellID:     "sh-42",
			Command:     "python train.py",
			Purpose:     "GPU training",
			StartedAtMs: now - 2000,
			EndedAtMs:   now,
			ExitCode:    &zero,
			Output:      "epoch 10 complete\n",
		},
	})

	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.wakes) != 1 {
		t.Fatalf("expected 1 WakeConversation call, got %d", len(host.wakes))
	}
	got := host.wakes[0]
	if got.ctxTargetNode != "node-home-caller" || got.req.GetMeta().GetTargetNodeId() != "node-home-caller" {
		t.Fatalf("expected wake routed to node-home-caller, got ctx=%q meta=%q", got.ctxTargetNode, got.req.GetMeta().GetTargetNodeId())
	}
	if !strings.Contains(got.req.GetText(), "node-gpu-target::sh-42") {
		t.Fatalf("expected machine-qualified shell handle in wake text, got:\n%s", got.req.GetText())
	}
}
