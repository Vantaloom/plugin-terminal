package service

import (
	"context"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
)

type countingFileHistoryClient struct {
	session_filesv1connect.FileHistoryServiceClient
	begins atomic.Int32
}

func (c *countingFileHistoryClient) BeginCommandSnapshot(_ context.Context, _ *connect.Request[sessionfilesv1.BeginCommandSnapshotRequest]) (*connect.Response[sessionfilesv1.BeginCommandSnapshotResponse], error) {
	c.begins.Add(1)
	return connect.NewResponse(&sessionfilesv1.BeginCommandSnapshotResponse{SnapshotId: "snap-local-1"}), nil
}

func TestL96R1RemoteStage2CommandSkipsOrphanLocalSessionFilesSnapshot(t *testing.T) {
	fhCli := &countingFileHistoryClient{}
	ch := &commandHistory{client: fhCli}
	dir := t.TempDir()

	// 1. Remote Stage 2 execution (`CallerNodeId: "node-home"` on `selfNodeID: "node-gpu-1"`) MUST return ""
	// and write zero orphan session-files snapshots on the remote machine (`H-03`).
	snapRemote := ch.begin(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-home-1",
		ToolCallId:     "tc-1",
		CallerNodeId:   "node-home",
		TargetNodeId:   "node-gpu-1",
	}, "node-gpu-1", "echo hello > out.txt", dir, []string{dir})
	if snapRemote != "" || fhCli.begins.Load() != 0 {
		t.Fatalf("expected 0 local BeginCommandSnapshot calls on remote Stage 2 execution, got snap=%q begins=%d", snapRemote, fhCli.begins.Load())
	}

	// 2. Local execution (`CallerNodeId: ""` or `"node-home"` on `selfNodeID: "node-home"`) snapshots normally.
	snapLocal := ch.begin(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-home-1",
		ToolCallId:     "tc-2",
		CallerNodeId:   "node-home",
		TargetNodeId:   "node-home",
	}, "node-home", "echo hello > out.txt", dir, []string{dir})
	if snapLocal != "snap-local-1" || fhCli.begins.Load() != 1 {
		t.Fatalf("expected local BeginCommandSnapshot to run, got snap=%q begins=%d", snapLocal, fhCli.begins.Load())
	}
}
