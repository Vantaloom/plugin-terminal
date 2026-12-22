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
	"vantaloom.dev/sdk/go/config"
)

// restoreCorpsesOnBoot implements `D-10`: when `vantaloom-pty` restarts, any previously `RUNNING`
// session turns into a `LOST` corpse retaining its saved 512 KiB screen and `firstCommand`!
func (d *Daemon) restoreCorpsesOnBoot() {
	snap, _ := d.store.Get()
	dirty := false
	for _, id := range snap.Order {
		meta, ok := snap.Sessions[id]
		if !ok {
			continue
		}
		if ptyv1.TerminalRunStatus(meta.Status) == ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING {
			meta.Status = int32(ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_LOST)
			dirty = true
		}
		if migrateLegacyOwner(&meta) {
			dirty = true
		}
		screenBytes, _ := os.ReadFile(filepath.Join(d.screensDir, id+".screen"))
		d.order = append(d.order, id)
		d.sessions[id] = &managedSession{
			nodeID: d.nodeID,
			meta:   meta,
			ring:   NewRingScreen(screenBytes),
			cols:   80,
			rows:   24,
		}
	}
	if dirty {
		d.saveSessionsSnapshot()
	}
}

func (d *Daemon) saveSessionsSnapshot() {
	d.mu.RLock()
	next := persistedStore{
		Order:    slices.Clone(d.order),
		Sessions: make(map[string]persistedSession, len(d.sessions)),
	}
	for id, ms := range d.sessions {
		ms.mu.Lock()
		next.Sessions[id] = ms.meta
		ms.mu.Unlock()
	}
	d.mu.RUnlock()

	_, _, _ = d.store.Update(0, func(_ persistedStore) (persistedStore, error) {
		return next, nil
	})
}

func (d *Daemon) flushDirtyScreens() {
	d.mu.RLock()
	list := make([]*managedSession, 0, len(d.sessions))
	for _, ms := range d.sessions {
		if ms.dirtyScreen.Swap(false) {
			list = append(list, ms)
		}
	}
	d.mu.RUnlock()

	for _, ms := range list {
		ms.mu.Lock()
		id := ms.meta.ID
		ms.mu.Unlock()
		screen, _ := ms.ring.Snapshot()
		dst := filepath.Join(d.screensDir, id+".screen")
		_ = config.WriteFileAtomic(dst, screen, 0o600)
	}
}

func (d *Daemon) periodicScreenSaver() {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-d.rootCtx.Done():
			return
		case <-ticker.C:
			d.flushDirtyScreens()
		}
	}
}

func (d *Daemon) GetTerminalScreen(_ context.Context, req *connect.Request[ptyv1.GetTerminalScreenRequest]) (*connect.Response[ptyv1.GetTerminalScreenResponse], error) {
	d.mu.RLock()
	ms, ok := d.sessions[req.Msg.SessionId]
	d.mu.RUnlock()
	if !ok {
		return connect.NewResponse(&ptyv1.GetTerminalScreenResponse{Exists: false}), nil
	}
	ms.mu.Lock()
	cols, rows := ms.cols, ms.rows
	ms.mu.Unlock()
	out := &ptyv1.GetTerminalScreenResponse{
		Exists:  true,
		Session: ms.toProto(),
		Cols:    uint32(cols),
		Rows:    uint32(rows),
	}
	if req.Msg.OffsetOnly {
		out.WriteOffset = ms.ring.TotalWritten()
	} else {
		out.Screen, out.WriteOffset = ms.ring.Snapshot()
	}
	return connect.NewResponse(out), nil
}

func (d *Daemon) writeInputInternal(sessionID string, data []byte) bool {
	d.mu.RLock()
	ms, ok := d.sessions[sessionID]
	d.mu.RUnlock()
	if !ok || len(data) == 0 {
		return false
	}

	var firstCaptured bool
	ms.mu.Lock()
	pt := ms.pty
	if ms.meta.FirstCommand == "" && pt != nil {
		for _, b := range data {
			if b == '\r' || b == '\n' {
				line := strings.TrimSpace(string(ms.inputLine))
				ms.inputLine = ms.inputLine[:0]
				if line != "" {
					ms.meta.FirstCommand = line
					firstCaptured = true
					break
				}
			} else if b == 0x7f || b == 0x08 {
				if len(ms.inputLine) > 0 {
					ms.inputLine = ms.inputLine[:len(ms.inputLine)-1]
				}
			} else if b == 0x03 || b == 0x15 {
				ms.inputLine = ms.inputLine[:0]
			} else if b >= 0x20 && len(ms.inputLine) < 512 {
				ms.inputLine = append(ms.inputLine, b)
			}
		}
	}
	ms.mu.Unlock()

	if pt == nil {
		return false
	}
	_, err := pt.Write(data)
	if firstCaptured {
		d.saveSessionsSnapshot()
		d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
			Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
			Session: ms.toProto(),
		})
	}
	return err == nil
}

func (d *Daemon) WriteTerminalInput(_ context.Context, req *connect.Request[ptyv1.WriteTerminalInputRequest]) (*connect.Response[ptyv1.WriteTerminalInputResponse], error) {
	ok := d.writeInputInternal(req.Msg.SessionId, req.Msg.Data)
	return connect.NewResponse(&ptyv1.WriteTerminalInputResponse{Accepted: ok}), nil
}

func (d *Daemon) ResizeTerminal(_ context.Context, req *connect.Request[ptyv1.ResizeTerminalRequest]) (*connect.Response[ptyv1.ResizeTerminalResponse], error) {
	d.mu.RLock()
	ms, ok := d.sessions[req.Msg.SessionId]
	d.mu.RUnlock()
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("terminal session not found: %s", req.Msg.SessionId))
	}
	cols := uint16(max(req.Msg.Cols, 10))
	rows := uint16(max(req.Msg.Rows, 4))
	ms.mu.Lock()
	ms.cols = cols
	ms.rows = rows
	pt := ms.pty
	ms.mu.Unlock()
	if pt != nil {
		if err := pt.Resize(cols, rows); err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("pty resize failed: %w", err))
		}
	}
	return connect.NewResponse(&ptyv1.ResizeTerminalResponse{}), nil
}

func (d *Daemon) RenameTerminalSession(_ context.Context, req *connect.Request[ptyv1.RenameTerminalSessionRequest]) (*connect.Response[ptyv1.RenameTerminalSessionResponse], error) {
	d.mu.RLock()
	ms, ok := d.sessions[req.Msg.SessionId]
	d.mu.RUnlock()
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("terminal session not found"))
	}
	ms.mu.Lock()
	ms.meta.Name = strings.TrimSpace(req.Msg.Name)
	ms.mu.Unlock()
	d.saveSessionsSnapshot()
	protoInfo := ms.toProto()
	d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
		Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
		Session: protoInfo,
	})
	return connect.NewResponse(&ptyv1.RenameTerminalSessionResponse{Session: protoInfo}), nil
}

func (d *Daemon) DropTerminalFile(_ context.Context, req *connect.Request[ptyv1.DropTerminalFileRequest]) (*connect.Response[ptyv1.DropTerminalFileResponse], error) {
	d.mu.RLock()
	_, ok := d.sessions[req.Msg.SessionId]
	d.mu.RUnlock()
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("terminal session not found"))
	}
	rawName := strings.TrimSpace(req.Msg.FileName)
	if rawName == "" || strings.Contains(rawName, "..") || strings.ContainsAny(rawName, `/\`) || strings.IndexByte(rawName, 0) >= 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid or empty file_name"))
	}
	base := filepath.Base(rawName)
	if base == "" || base == "." || base == ".." || base != rawName {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid file_name"))
	}
	dir := filepath.Join(d.dropsDir, req.Msg.SessionId)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	dst := filepath.Join(dir, base)
	if err := os.WriteFile(dst, req.Msg.Data, 0o600); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&ptyv1.DropTerminalFileResponse{SavedPath: dst}), nil
}
