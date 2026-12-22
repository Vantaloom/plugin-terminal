package service

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

type processWaker struct {
	host       acp_hostv1connect.AcpHostServiceClient
	selfNodeID string

	mu            sync.Mutex
	killedByTool  map[string]bool
	callerByShell map[string]string
}

func newProcessWaker(host acp_hostv1connect.AcpHostServiceClient, selfNodeID ...string) *processWaker {
	self := node.LocalID
	if len(selfNodeID) > 0 && strings.TrimSpace(selfNodeID[0]) != "" {
		self = strings.TrimSpace(selfNodeID[0])
	}
	return &processWaker{
		host:          host,
		selfNodeID:    self,
		killedByTool:  map[string]bool{},
		callerByShell: map[string]string{},
	}
}

func (w *processWaker) noteAgentKill(shellID string) {
	w.mu.Lock()
	w.killedByTool[shellID] = true
	w.mu.Unlock()
}

func (w *processWaker) noteCallerNode(shellID, callerNodeID string) {
	clean := strings.TrimSpace(callerNodeID)
	if shellID == "" || clean == "" {
		return
	}
	w.mu.Lock()
	w.callerByShell[shellID] = clean
	w.mu.Unlock()
}

func (w *processWaker) handle(ev harness.ProcessEvent) {
	snap := ev.Snapshot
	conv := strings.TrimSpace(ev.ConversationID)
	if conv == "" || w.host == nil {
		return
	}
	w.mu.Lock()
	callerNode := w.callerByShell[snap.ShellID]
	var byAgent bool
	if ev.Kind == "exited" {
		byAgent = w.killedByTool[snap.ShellID]
		delete(w.killedByTool, snap.ShellID)
		delete(w.callerByShell, snap.ShellID)
	}
	w.mu.Unlock()
	if ev.Kind == "exited" && byAgent {
		return
	}

	targetWakeNode := "local"
	displayEv := ev
	if callerNode != "" && !node.IsLocal(callerNode, w.selfNodeID) {
		targetWakeNode = callerNode
		if w.selfNodeID != "" && w.selfNodeID != node.LocalID && !strings.Contains(displayEv.Snapshot.ShellID, "::") {
			displayEv.Snapshot.ShellID = w.selfNodeID + "::" + displayEv.Snapshot.ShellID
		}
	}

	label := "后台命令 " + firstNonEmptyString(snap.Purpose, snap.Command)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if targetWakeNode != "local" {
		ctx = node.WithTargetNode(ctx, targetWakeNode)
	}
	_, err := w.host.WakeConversation(ctx, connect.NewRequest(&acphostv1.WakeConversationRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: targetWakeNode},
		ConversationId: conv,
		Source:         "background-process",
		SourceLabel:    label,
		Text:           describeProcessEvent(displayEv),
	}))
	if err != nil {
		log.Printf("[terminal] wake %s (node=%s) for %s: %v", conv, targetWakeNode, snap.ShellID, err)
	}
}

func describeProcessEvent(ev harness.ProcessEvent) string {
	snap := ev.Snapshot
	name := fmt.Sprintf("Background command %s `%s`", snap.ShellID, snap.Command)
	if p := strings.TrimSpace(snap.Purpose); p != "" {
		name += " (" + p + ")"
	}
	started := time.UnixMilli(snap.StartedAtMs)
	var head string
	switch {
	case ev.Kind == "notify":
		head = fmt.Sprintf("%s is still running after %s (you asked to hear back). Output so far:", name, time.Since(started).Round(time.Second))
	case snap.Killed:
		head = fmt.Sprintf("%s was stopped by the user after %s. Last output:", name, endedAfter(snap, started))
	default:
		code := -1
		if snap.ExitCode != nil {
			code = *snap.ExitCode
		}
		head = fmt.Sprintf("%s exited with code %d after %s. Last output:", name, code, endedAfter(snap, started))
	}
	out := strings.TrimRight(snap.Output, "\n")
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	if strings.TrimSpace(snap.Stderr) != "" && ev.Kind == "exited" {
		out += "\n\nstderr:\n" + strings.TrimRight(snap.Stderr, "\n")
	}
	return head + "\n" + out + "\n\nRead more with vantaloom_process_output (shell_id " + snap.ShellID + ")."
}

func endedAfter(snap harness.ExecSnapshot, started time.Time) time.Duration {
	if snap.EndedAtMs > 0 {
		return time.UnixMilli(snap.EndedAtMs).Sub(started).Round(time.Second)
	}
	return time.Since(started).Round(time.Second)
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
