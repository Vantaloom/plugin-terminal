package daemon

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

// ListTerminalProcesses lists every running terminal's shell and the processes its job holds (Windows; elsewhere the
// collector follows the process group and the parent chain), for resource usage (L50 / L51).
func (d *Daemon) ListTerminalProcesses(_ context.Context, _ *connect.Request[ptyv1.ListTerminalProcessesRequest]) (*connect.Response[ptyv1.ListTerminalProcessesResponse], error) {
	d.mu.RLock()
	sessions := make([]*managedSession, 0, len(d.order))
	for _, id := range d.order {
		if ms := d.sessions[id]; ms != nil {
			sessions = append(sessions, ms)
		}
	}
	d.mu.RUnlock()

	out := &ptyv1.ListTerminalProcessesResponse{DaemonPid: int32(os.Getpid())}
	for _, ms := range sessions {
		ms.mu.Lock()
		pt, meta := ms.pty, ms.meta
		ms.mu.Unlock()
		if pt == nil || pt.PID() <= 0 {
			continue
		}
		select {
		case <-pt.Done():
			continue
		default:
		}
		members, err := pt.MemberPIDs()
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("terminal %s: list its processes: %w", meta.ID, err))
		}
		tp := &ptyv1.TerminalProcess{
			SessionId:       meta.ID,
			ConversationIds: slices.Clone(meta.ConversationIDs),
			Name:            terminalDisplayName(meta),
			Pid:             int32(pt.PID()),
		}
		for _, pid := range members {
			tp.MemberPids = append(tp.MemberPids, int32(pid))
		}
		out.Processes = append(out.Processes, tp)
	}
	return connect.NewResponse(out), nil
}

// terminalDisplayName is the name the terminal tab shows: the user's name, else the automatic one, else the shell.
func terminalDisplayName(meta persistedSession) string {
	for _, s := range []string{meta.Name, meta.AutoName, meta.Shell} {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return meta.ID
}
