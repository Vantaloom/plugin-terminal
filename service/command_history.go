package service

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/sdk/go/filehistory"
	"vantaloom.dev/sdk/go/node"
)

// Commands that edit files (sed -i, redirects into a file, Set-Content, cp/mv, …) get the workspace root they run in
// snapshotted before and after by builtin.session-files' file history; the files they changed come back with the
// result (foreground) or are recorded when the process exits (background). Other commands cost nothing: the
// edit-class check is local.

type commandHistory struct {
	client session_filesv1connect.FileHistoryServiceClient
}

// begin snapshots the root cwd lives in when the command edits files; "" means nothing to follow.
// When servicing a remote Stage 2 command execution (`callerNodeID != ""` and `!node.IsLocal(callerNodeID, selfNodeID)`),
// skip writing orphan local `session-files` blobs on the remote machine because the conversation resides on the caller node.
func (h *commandHistory) begin(msg *harnessv1.InvokeCapabilityToolRequest, selfNodeID, command, cwd string, roots []string, background ...bool) string {
	if h == nil || msg.GetConversationId() == "" {
		return ""
	}
	if caller := strings.TrimSpace(msg.GetCallerNodeId()); caller != "" && !node.IsLocal(caller, selfNodeID) {
		return ""
	}
	if !filehistory.CommandIsEditClass(command) {
		if len(background) == 0 || !background[0] || msg.GetRoundId() == "" {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, e := h.client.BeginRunSnapshot(ctx, connect.NewRequest(&sessionfilesv1.BeginRunSnapshotRequest{Run: &sessionfilesv1.RunSnapshot{
			ConversationId: msg.GetConversationId(), RoundId: msg.GetRoundId(), Roots: []string{rootContaining(cwd, roots)}, TransactionId: "background",
		}}))
		if e != nil {
			log.Printf("[terminal] background history unavailable: %v", e)
			return ""
		}
		return "bg:" + r.Msg.SnapshotId
	}
	root := rootContaining(cwd, roots)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := h.client.BeginCommandSnapshot(ctx, connect.NewRequest(&sessionfilesv1.BeginCommandSnapshotRequest{
		Meta:             &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:   msg.GetConversationId(),
		ToolCallId:       msg.GetToolCallId(),
		Command:          command,
		Roots:            []string{root},
		RoundId:          msg.GetRoundId(),
		TargetFileNodeId: strings.TrimSpace(msg.GetTargetNodeId()),
	}))
	if err != nil {
		// The command still runs; its changes just will not show up as a file history entry.
		log.Printf("[terminal] file history: snapshot before %q: %v", command, err)
		return ""
	}
	return res.Msg.GetSnapshotId()
}

// finish compares the root with its snapshot and returns what the command changed.
func (h *commandHistory) finish(snapshotID, toolName string) []*harnessv1.CapabilityToolFileChange {
	if h == nil || snapshotID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if id, ok := strings.CutPrefix(snapshotID, "bg:"); ok {
		if _, err := h.client.FinishRunSnapshot(ctx, connect.NewRequest(&sessionfilesv1.FinishRunSnapshotRequest{SnapshotId: id})); err != nil {
			log.Printf("[terminal] background history: %v", err)
		}
		return nil
	}
	res, err := h.client.FinishCommandSnapshot(ctx, connect.NewRequest(&sessionfilesv1.FinishCommandSnapshotRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, SnapshotId: snapshotID, ToolName: toolName,
	}))
	if err != nil {
		log.Printf("[terminal] file history: snapshot after: %v", err)
		return nil
	}
	out := make([]*harnessv1.CapabilityToolFileChange, 0, len(res.Msg.GetChanges()))
	for _, c := range res.Msg.GetChanges() {
		out = append(out, &harnessv1.CapabilityToolFileChange{
			Path: c.GetPath(), Kind: c.GetKind(), UnifiedDiff: c.GetUnifiedDiff(),
			Additions: c.GetAdditions(), Deletions: c.GetDeletions(), MutationId: res.Msg.GetMutationId(),
			NodeId: c.GetNodeId(),
		})
	}
	return out
}

func (h *commandHistory) cancel(snapshotID string) {
	if h == nil || snapshotID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if id, ok := strings.CutPrefix(snapshotID, "bg:"); ok {
		if _, err := h.client.CancelRunSnapshot(ctx, connect.NewRequest(&sessionfilesv1.CancelRunSnapshotRequest{SnapshotId: id})); err != nil {
			log.Printf("[terminal] background cancellation: %v", err)
		}
		return
	}
	if _, err := h.client.CancelCommandSnapshot(ctx, connect.NewRequest(&sessionfilesv1.CancelCommandSnapshotRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, SnapshotId: snapshotID,
	})); err != nil {
		log.Printf("[terminal] file history: drop snapshot: %v", err)
	}
}

// rootContaining is the workspace root cwd is inside (the deepest one), or cwd itself when it is in none.
func rootContaining(cwd string, roots []string) string {
	best := ""
	for _, r := range roots {
		rel, err := filepath.Rel(r, cwd)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(r) > len(best) {
			best = r
		}
	}
	if best == "" {
		return cwd
	}
	return best
}
