package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	resourcesv1 "vantaloom.dev/proto/gen/vantaloom/resources/v1"
	"vantaloom.dev/proto/gen/vantaloom/resources/v1/resourcesv1connect"
	"vantaloom.dev/sdk/go/harness"
)

// ProcessOwner is the `resources.processes.terminal` provider (L50 / L51): the commands `vantaloom_exec` runs for
// conversations, the interactive terminals (asked from the resident vantaloom-pty daemon) and the daemon itself
// (Vantaloom's own process, outside the kernel's tree). A daemon that is not running is not started for this: no
// daemon, no terminals.
type ProcessOwner struct {
	resourcesv1connect.UnimplementedProcessOwnerServiceHandler
	cap *CapabilityHandler
	gw  *Gateway
}

func NewProcessOwner(cap *CapabilityHandler, gw *Gateway) *ProcessOwner {
	return &ProcessOwner{cap: cap, gw: gw}
}

// terminalListTimeout bounds the daemon call: a sample waits for it.
const terminalListTimeout = 2 * time.Second

func (o *ProcessOwner) ListOwnedProcesses(ctx context.Context, _ *connect.Request[resourcesv1.ListOwnedProcessesRequest]) (*connect.Response[resourcesv1.ListOwnedProcessesResponse], error) {
	out := &resourcesv1.ListOwnedProcessesResponse{}
	running, failed, err := o.cap.runningCommands(ctx)
	if err != nil {
		return nil, err
	}
	if failed > 0 {
		out.Problems = append(out.Problems, fmt.Sprintf("%d command(s): their processes could not be listed", failed))
	}
	for _, r := range running {
		out.Groups = append(out.Groups, &resourcesv1.OwnedProcessGroup{
			Id:             "command:" + r.ShellID,
			ConversationId: r.ConversationID,
			Kind:           resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_COMMAND,
			Label:          r.Command,
			RootPid:        int32(r.PID),
			MemberPids:     int32sOf(r.MemberPIDs),
			Background:     r.Background,
		})
	}

	if o.gw == nil {
		return connect.NewResponse(out), nil
	}
	disc, ok := o.gw.runningDaemon()
	if !ok {
		return connect.NewResponse(out), nil
	}
	daemonPID := int32(disc.PID)
	cCtx, cancel := context.WithTimeout(ctx, terminalListTimeout)
	defer cancel()
	client := ptyv1connect.NewTerminalSessionsServiceClient(o.gw.rpcCli, "http://"+disc.Addr)
	req := connect.NewRequest(&ptyv1.ListTerminalProcessesRequest{})
	if disc.Token != "" {
		req.Header().Set("X-Vtl-Pty-Token", disc.Token)
	}
	res, err := client.ListTerminalProcesses(cCtx, req)
	switch {
	case err == nil:
		if res.Msg.DaemonPid > 0 {
			daemonPID = res.Msg.DaemonPid
		}
		for _, p := range res.Msg.Processes {
			out.Groups = append(out.Groups, terminalGroups(p)...)
		}
	case connect.CodeOf(err) == connect.CodeUnimplemented:
		out.Problems = append(out.Problems, "terminals: the running vantaloom-pty daemon predates process listing (restart it)")
	default:
		out.Problems = append(out.Problems, fmt.Sprintf("terminals: %v", err))
	}
	if daemonPID > 0 {
		out.Groups = append(out.Groups, &resourcesv1.OwnedProcessGroup{
			Id:      "pty-daemon",
			Kind:    resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_SERVICE,
			Label:   "vantaloom-pty",
			RootPid: daemonPID,
		})
	}
	return connect.NewResponse(out), nil
}

// EndOwnedProcessGroup ends a command (killed) or a terminal (closed in the pty daemon: in every conversation it
// belongs to) for the task manager's "end task" (L72). The pty daemon itself is Vantaloom's own service: not ended here.
func (o *ProcessOwner) EndOwnedProcessGroup(ctx context.Context, req *connect.Request[resourcesv1.EndOwnedProcessGroupRequest]) (*connect.Response[resourcesv1.EndOwnedProcessGroupResponse], error) {
	id := strings.TrimSpace(req.Msg.GetGroupId())
	switch {
	case strings.HasPrefix(id, "command:"):
		shellID := strings.TrimPrefix(id, "command:")
		if err := o.cap.procSup.KillContext(ctx, shellID); err != nil {
			if errors.Is(err, harness.ErrUnknownShell) {
				return nil, connect.NewError(connect.CodeNotFound, err)
			}
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		return connect.NewResponse(&resourcesv1.EndOwnedProcessGroupResponse{Detail: "command " + shellID + " killed"}), nil
	case strings.HasPrefix(id, "terminal:"):
		session, _, _ := strings.Cut(strings.TrimPrefix(id, "terminal:"), "@")
		if err := o.closeTerminal(ctx, session); err != nil {
			return nil, err
		}
		return connect.NewResponse(&resourcesv1.EndOwnedProcessGroupResponse{Detail: "terminal " + session + " closed"}), nil
	case id == "pty-daemon":
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the pty daemon is Vantaloom's own service and is not ended from here"))
	}
	return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no process group %q", id))
}

func (o *ProcessOwner) closeTerminal(ctx context.Context, session string) error {
	if o.gw == nil {
		return connect.NewError(connect.CodeUnavailable, errors.New("no terminal gateway"))
	}
	disc, ok := o.gw.runningDaemon()
	if !ok {
		return connect.NewError(connect.CodeNotFound, errors.New("the pty daemon is not running"))
	}
	cCtx, cancel := context.WithTimeout(ctx, terminalListTimeout)
	defer cancel()
	client := ptyv1connect.NewTerminalSessionsServiceClient(o.gw.rpcCli, "http://"+disc.Addr)
	req := connect.NewRequest(&ptyv1.CloseTerminalSessionRequest{Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, SessionId: session})
	if disc.Token != "" {
		req.Header().Set("X-Vtl-Pty-Token", disc.Token)
	}
	if _, err := client.CloseTerminalSession(cCtx, req); err != nil {
		return connect.NewError(connect.CodeOf(err), fmt.Errorf("close terminal %s: %w", session, err))
	}
	return nil
}

// terminalGroups: a terminal counts in every conversation it belongs to (L62: one terminal can serve several), one group
// per conversation (`terminal:<terminal>@<conversation>`); a user terminal is one group of no conversation.
func terminalGroups(p *ptyv1.TerminalProcess) []*resourcesv1.OwnedProcessGroup {
	group := func(id, conv string) *resourcesv1.OwnedProcessGroup {
		return &resourcesv1.OwnedProcessGroup{
			Id:             id,
			ConversationId: conv,
			Kind:           resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_TERMINAL,
			Label:          p.Name,
			RootPid:        p.Pid,
			MemberPids:     p.MemberPids,
		}
	}
	if len(p.ConversationIds) == 0 {
		return []*resourcesv1.OwnedProcessGroup{group("terminal:"+p.SessionId, "")}
	}
	out := make([]*resourcesv1.OwnedProcessGroup, 0, len(p.ConversationIds))
	for _, conv := range p.ConversationIds {
		out = append(out, group("terminal:"+p.SessionId+"@"+conv, conv))
	}
	return out
}

func int32sOf(v []int) []int32 {
	if len(v) == 0 {
		return nil
	}
	out := make([]int32, len(v))
	for i, n := range v {
		out[i] = int32(n)
	}
	return out
}
