package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"

	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1/agent_processesv1connect"
	"vantaloom.dev/sdk/go/harness"
)

// defaultDockOutputBytes bounds one output read from the composer dock (head + tail kept when larger).
const defaultDockOutputBytes = 64 * 1024

// AgentProcessHandler serves the workbench's view of processes the agent started through `vantaloom_exec`
// (the composer dock lists, tails and stops them). It shares the capability handler's supervisor, so the dock
// and the agent's own `vantaloom_process_*` tools always see the same processes.
type AgentProcessHandler struct {
	agent_processesv1connect.UnimplementedAgentProcessServiceHandler
	cap *CapabilityHandler
}

// NewAgentProcessHandler exposes `capSvc`'s process supervisor to the workbench.
func NewAgentProcessHandler(capSvc *CapabilityHandler) *AgentProcessHandler {
	return &AgentProcessHandler{cap: capSvc}
}

func (h *AgentProcessHandler) ListAgentProcesses(
	ctx context.Context,
	req *connect.Request[agentprocessesv1.ListAgentProcessesRequest],
) (*connect.Response[agentprocessesv1.ListAgentProcessesResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	snaps, err := h.cap.listCommands(ctx, convID)
	if err != nil {
		return nil, err
	}
	out := make([]*agentprocessesv1.AgentProcess, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, agentProcessFromSnapshot(s))
	}
	return connect.NewResponse(&agentprocessesv1.ListAgentProcessesResponse{Processes: out}), nil
}

func (h *AgentProcessHandler) ReadAgentProcessOutput(
	_ context.Context,
	req *connect.Request[agentprocessesv1.ReadAgentProcessOutputRequest],
) (*connect.Response[agentprocessesv1.ReadAgentProcessOutputResponse], error) {
	ctx, shellID, err := ownedShellContext(req.Msg.GetConversationId(), req.Msg.GetShellId())
	if err != nil {
		return nil, err
	}
	maxBytes := int(req.Msg.GetMaxBytes())
	if maxBytes <= 0 {
		maxBytes = defaultDockOutputBytes
	}
	snap, err := h.cap.procSup.ReadOutput(ctx, shellID, req.Msg.GetFromOffset(), 0, maxBytes)
	if err != nil {
		return nil, shellLookupError(err)
	}
	return connect.NewResponse(&agentprocessesv1.ReadAgentProcessOutputResponse{
		Process:    agentProcessFromSnapshot(snap),
		Output:     snap.Output,
		Truncated:  snap.Truncated,
		NextOffset: snap.NextOffset,
	}), nil
}

func (h *AgentProcessHandler) KillAgentProcess(
	_ context.Context,
	req *connect.Request[agentprocessesv1.KillAgentProcessRequest],
) (*connect.Response[agentprocessesv1.KillAgentProcessResponse], error) {
	ctx, shellID, err := ownedShellContext(req.Msg.GetConversationId(), req.Msg.GetShellId())
	if err != nil {
		return nil, err
	}
	if err := h.cap.procSup.KillContext(ctx, shellID); err != nil {
		return nil, shellLookupError(err)
	}
	// Give the exit watcher a moment to commit the exit code so the dock shows the final state at once.
	snap, err := h.cap.procSup.ReadOutput(ctx, shellID, ^uint64(0)>>1, 300*time.Millisecond, 1)
	if err != nil {
		return nil, shellLookupError(err)
	}
	return connect.NewResponse(&agentprocessesv1.KillAgentProcessResponse{Process: agentProcessFromSnapshot(snap)}), nil
}

// ownedShellContext validates the request ids and returns a context that makes the supervisor enforce
// that `shellID` belongs to `conversationID`.
func ownedShellContext(conversationID, shellID string) (context.Context, string, error) {
	convID := strings.TrimSpace(conversationID)
	id := strings.TrimSpace(shellID)
	if convID == "" || id == "" {
		return nil, "", connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id and shell_id are required"))
	}
	return harness.WithConversationID(context.Background(), convID), id, nil
}

func shellLookupError(err error) error {
	switch {
	case errors.Is(err, harness.ErrUnknownShell):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, harness.ErrShellConversationMismatch):
		return connect.NewError(connect.CodePermissionDenied, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}

func agentProcessFromSnapshot(s harness.ExecSnapshot) *agentprocessesv1.AgentProcess {
	p := &agentprocessesv1.AgentProcess{
		ShellId:         s.ShellID,
		Command:         s.Command,
		Purpose:         s.Purpose,
		Cwd:             s.Cwd,
		Background:      s.Background,
		Running:         s.Running,
		StartedAtUnixMs: s.StartedAtMs,
		EndedAtUnixMs:   s.EndedAtMs,
		Killed:          s.Killed,
		NotifyAtUnixMs:  s.NotifyAtMs,
	}
	if s.ExitCode != nil {
		code := int32(*s.ExitCode)
		p.ExitCode = &code
	}
	return p
}
