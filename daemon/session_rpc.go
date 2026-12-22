package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

func (d *Daemon) ListTerminalSessions(_ context.Context, _ *connect.Request[ptyv1.ListTerminalSessionsRequest]) (*connect.Response[ptyv1.ListTerminalSessionsResponse], error) {
	d.mu.RLock()
	out := make([]*ptyv1.TerminalSessionInfo, 0, len(d.order))
	for _, id := range d.order {
		if ms, ok := d.sessions[id]; ok {
			out = append(out, ms.toProto())
		}
	}
	d.mu.RUnlock()
	return connect.NewResponse(&ptyv1.ListTerminalSessionsResponse{Sessions: out}), nil
}

func shortSessionNodeTag(nodeID string) string {
	s := strings.ToLower(strings.TrimSpace(nodeID))
	s = strings.TrimPrefix(s, "node-")
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < 6; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (d *Daemon) mintSessionID() string {
	if tag := shortSessionNodeTag(d.nodeID); tag != "" && tag != "local" {
		return fmt.Sprintf("term-%s-%x-%d", tag, time.Now().UnixMilli(), d.idSeq.Add(1))
	}
	return fmt.Sprintf("term-%x-%d", time.Now().UnixMilli(), d.idSeq.Add(1))
}

func (d *Daemon) CreateTerminalSession(_ context.Context, req *connect.Request[ptyv1.CreateTerminalSessionRequest]) (*connect.Response[ptyv1.CreateTerminalSessionResponse], error) {
	cmdID := ""
	if req.Msg.Meta != nil {
		cmdID = strings.TrimSpace(req.Msg.Meta.CommandId)
	}
	if cmdID != "" {
		d.mu.RLock()
		existingID, dup := d.seenCmdIDs[cmdID]
		if dup {
			ms := d.sessions[existingID]
			d.mu.RUnlock()
			if ms != nil {
				scr, off := ms.ring.Snapshot()
				return connect.NewResponse(&ptyv1.CreateTerminalSessionResponse{
					Session:       ms.toProto(),
					InitialScreen: scr,
					WriteOffset:   off,
				}), nil
			}
		} else {
			d.mu.RUnlock()
		}
	}

	chosen, shellErr := resolveRequestedShell(detectLocalShells(), req.Msg.ShellId)
	if shellErr != nil {
		return nil, shellErr
	}
	cwd, cwdErr := resolveAndValidateCwd(req.Msg.Cwd)
	if cwdErr != nil {
		return nil, cwdErr
	}

	id := d.mintSessionID()
	if pref := strings.TrimSpace(req.Msg.PreferredId); isSafeSessionID(pref) {
		d.mu.RLock()
		_, clash := d.sessions[pref]
		d.mu.RUnlock()
		if !clash {
			id = pref
		}
	}
	cols := uint16(req.Msg.Cols)
	if cols == 0 {
		cols = 80
	}
	rows := uint16(req.Msg.Rows)
	if rows == 0 {
		rows = 24
	}
	initCmd := strings.TrimSpace(req.Msg.Command)

	ms := &managedSession{
		nodeID: d.nodeID,
		meta: persistedSession{
			ID:              id,
			ConversationIDs: changeConversations(nil, false, nil, []string{req.Msg.ConversationId}),
			Name:            strings.TrimSpace(req.Msg.Name),
			AutoName:        filepath.Base(chosen.Program),
			Cwd:             cwd,
			Shell:           chosen.Program,
			ShellID:         chosen.Id,
			Machine:         d.effectiveMachine(req.Msg.Machine),
			MachineName:     req.Msg.MachineName,
			Command:         initCmd,
			FirstCommand:    initCmd,
			Status:          int32(ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING),
			OS:              platformOSLabel(),
			Generation:      1,
		},
		ring: NewRingScreen(nil),
		cols: cols,
		rows: rows,
	}

	d.mu.Lock()
	d.order = append(d.order, id)
	d.sessions[id] = ms
	d.recordCommandIDLocked(cmdID, id)
	d.mu.Unlock()

	if err := d.spawnIntoSession(ms, initCmd, "", req.Msg.GetLaunchEnv()); err != nil {
		d.mu.Lock()
		delete(d.sessions, id)
		d.order = slices.DeleteFunc(d.order, func(x string) bool { return x == id })
		d.deleteSessionCommandIDsLocked(id)
		d.mu.Unlock()
		var cErr *connect.Error
		if errors.As(err, &cErr) {
			return nil, cErr
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	d.saveSessionsSnapshot()
	protoInfo := ms.toProto()
	d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
		Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
		Session: protoInfo,
	})
	scr, off := ms.ring.Snapshot()
	return connect.NewResponse(&ptyv1.CreateTerminalSessionResponse{
		Session:       protoInfo,
		InitialScreen: scr,
		WriteOffset:   off,
	}), nil
}

func (d *Daemon) RestartTerminalSession(_ context.Context, req *connect.Request[ptyv1.RestartTerminalSessionRequest]) (*connect.Response[ptyv1.RestartTerminalSessionResponse], error) {
	d.mu.RLock()
	ms, ok := d.sessions[req.Msg.SessionId]
	d.mu.RUnlock()
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("terminal session not found"))
	}

	ms.mu.Lock()
	rawCwd := ms.meta.Cwd
	ms.mu.Unlock()
	if _, cwdErr := resolveAndValidateCwd(rawCwd); cwdErr != nil {
		return nil, cwdErr
	}

	ms.mu.Lock()
	oldPTY := ms.pty
	ms.pty = nil
	if req.Msg.Cols > 0 {
		ms.cols = uint16(req.Msg.Cols)
	}
	if req.Msg.Rows > 0 {
		ms.rows = uint16(req.Msg.Rows)
	}
	ms.meta.Generation++
	prefill := ms.meta.FirstCommand
	ms.mu.Unlock()

	if oldPTY != nil {
		_ = oldPTY.Close()
	}

	// Append `CorpseTail` + CRLF onto the 512 KiB screen so previous generation stays cleanly on top!
	curScr, _ := ms.ring.Snapshot()
	suffix := CorpseTail
	if len(curScr) > 0 && curScr[len(curScr)-1] != '\n' {
		suffix = append(slices.Clone(CorpseTail), '\r', '\n')
	}
	_, _ = ms.ring.Write(suffix)
	ms.dirtyScreen.Store(true)

	if err := d.spawnIntoSession(ms, "", prefill, req.Msg.GetLaunchEnv()); err != nil {
		ms.mu.Lock()
		ms.meta.Status = int32(ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_FAILED)
		ms.mu.Unlock()
		d.saveSessionsSnapshot()
		d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
			Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
			Session: ms.toProto(),
		})
		var cErr *connect.Error
		if errors.As(err, &cErr) {
			return nil, cErr
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	d.saveSessionsSnapshot()
	protoInfo := ms.toProto()
	d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
		Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
		Session: protoInfo,
	})
	scr, off := ms.ring.Snapshot()
	return connect.NewResponse(&ptyv1.RestartTerminalSessionResponse{
		Session:     protoInfo,
		Screen:      scr,
		WriteOffset: off,
	}), nil
}

func (d *Daemon) CloseTerminalSession(_ context.Context, req *connect.Request[ptyv1.CloseTerminalSessionRequest]) (*connect.Response[ptyv1.CloseTerminalSessionResponse], error) {
	id := strings.TrimSpace(req.Msg.SessionId)
	d.mu.Lock()
	ms, ok := d.sessions[id]
	var subs []*subscriber
	if ok {
		delete(d.sessions, id)
		d.order = slices.DeleteFunc(d.order, func(x string) bool { return x == id })
		d.deleteSessionCommandIDsLocked(id)
		subs = make([]*subscriber, 0, len(d.subs))
		for _, sub := range d.subs {
			subs = append(subs, sub)
		}
	}
	d.mu.Unlock()
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("terminal session not found: %s", id))
	}

	pruneSessionFromSubscribers(subs, id)

	ms.mu.Lock()
	pt := ms.pty
	ms.pty = nil
	ms.mu.Unlock()
	if pt != nil {
		_ = pt.Close()
	}
	_ = os.Remove(filepath.Join(d.screensDir, id+".screen"))
	_ = os.RemoveAll(filepath.Join(d.dropsDir, id))
	d.saveSessionsSnapshot()
	d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
		Kind:             ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_REMOVED,
		RemovedSessionId: id,
	})
	return connect.NewResponse(&ptyv1.CloseTerminalSessionResponse{}), nil
}
