package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

type subCursor struct {
	sentOffset  uint64
	ackedOffset uint64
}

type subscriber struct {
	id        string
	mu        sync.Mutex
	cursors   map[string]*subCursor
	wakeCh    chan struct{}
	metaCh    chan *ptyv1.StreamTerminalEventsResponse
	evictOnce sync.Once
	evictedCh chan struct{}
}

func (s *subscriber) signal() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *subscriber) evict() {
	s.evictOnce.Do(func() {
		close(s.evictedCh)
	})
}

type pendingOutputFrame struct {
	sessionID string
	chunk     []byte
	endOffset uint64
}

func pruneSessionFromSubscribers(subs []*subscriber, sessionID string) {
	for _, sub := range subs {
		sub.mu.Lock()
		delete(sub.cursors, sessionID)
		sub.mu.Unlock()
	}
}

func (d *Daemon) broadcastMeta(ev *ptyv1.StreamTerminalEventsResponse) {
	d.mu.RLock()
	subs := make([]*subscriber, 0, len(d.subs))
	for _, sub := range d.subs {
		subs = append(subs, sub)
	}
	d.mu.RUnlock()

	for _, sub := range subs {
		select {
		case sub.metaCh <- ev:
			sub.signal()
		default:
		}
	}
}

func (d *Daemon) wakeAllOutputSubscribers() {
	d.mu.RLock()
	for _, sub := range d.subs {
		sub.signal()
	}
	d.mu.RUnlock()
}

func (d *Daemon) ackSubscriber(sub *subscriber, sessionID string, ackedOffset uint64) error {
	if sub == nil {
		return connect.NewError(connect.CodeNotFound, fmt.Errorf("subscriber is nil"))
	}
	sessKey := strings.TrimSpace(sessionID)

	d.mu.RLock()
	_, sessOk := d.sessions[sessKey]
	d.mu.RUnlock()
	if !sessOk {
		return connect.NewError(connect.CodeNotFound, fmt.Errorf("terminal session not found: %s", sessKey))
	}

	sub.mu.Lock()
	cur, exists := sub.cursors[sessKey]
	if !exists {
		cur = &subCursor{sentOffset: ackedOffset, ackedOffset: ackedOffset}
		sub.cursors[sessKey] = cur
	} else if ackedOffset > cur.ackedOffset {
		cur.ackedOffset = ackedOffset
	}
	sub.mu.Unlock()
	sub.signal()
	return nil
}

func (d *Daemon) ackInternal(subID, sessionID string, ackedOffset uint64) error {
	subKey := strings.TrimSpace(subID)

	d.mu.RLock()
	sub, subOk := d.subs[subKey]
	d.mu.RUnlock()
	if !subOk {
		return connect.NewError(connect.CodeNotFound, fmt.Errorf("subscriber not found: %s", subKey))
	}
	return d.ackSubscriber(sub, sessionID, ackedOffset)
}

func (d *Daemon) AckTerminalOutput(_ context.Context, req *connect.Request[ptyv1.AckTerminalOutputRequest]) (*connect.Response[ptyv1.AckTerminalOutputResponse], error) {
	if err := d.ackInternal(req.Msg.SubscriberId, req.Msg.SessionId, req.Msg.AckedOffset); err != nil {
		return nil, err
	}
	return connect.NewResponse(&ptyv1.AckTerminalOutputResponse{}), nil
}

func (d *Daemon) registerSub(subID string) (*subscriber, []*ptyv1.TerminalSessionInfo) {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		subID = fmt.Sprintf("sub-%d", d.idSeq.Add(1))
	}
	sub := &subscriber{
		id:        subID,
		cursors:   make(map[string]*subCursor),
		wakeCh:    make(chan struct{}, 1),
		metaCh:    make(chan *ptyv1.StreamTerminalEventsResponse, 64),
		evictedCh: make(chan struct{}),
	}

	d.mu.Lock()
	prev := d.subs[subID]
	snap := make([]*ptyv1.TerminalSessionInfo, 0, len(d.order))
	for _, id := range d.order {
		if ms, ok := d.sessions[id]; ok {
			off := ms.ring.TotalWritten()
			sub.cursors[id] = &subCursor{sentOffset: off, ackedOffset: off}
			snap = append(snap, ms.toProto())
		}
	}
	d.subs[subID] = sub
	d.mu.Unlock()

	if prev != nil {
		prev.evict()
	}
	return sub, snap
}

func (d *Daemon) unregisterSub(sub *subscriber) {
	if sub == nil {
		return
	}
	d.mu.Lock()
	if cur, ok := d.subs[sub.id]; ok && cur == sub {
		delete(d.subs, sub.id)
	}
	d.mu.Unlock()
}

func (d *Daemon) drainSubscriberOutput(sub *subscriber) []pendingOutputFrame {
	d.mu.RLock()
	ids := slices.Clone(d.order)
	sessions := make([]*managedSession, 0, len(ids))
	liveSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if ms, ok := d.sessions[id]; ok {
			sessions = append(sessions, ms)
			liveSet[id] = struct{}{}
		}
	}
	d.mu.RUnlock()

	var frames []pendingOutputFrame
	sub.mu.Lock()
	defer sub.mu.Unlock()

	for cid := range sub.cursors {
		if _, alive := liveSet[cid]; !alive {
			delete(sub.cursors, cid)
		}
	}

	for _, ms := range sessions {
		ms.mu.Lock()
		id := ms.meta.ID
		ms.mu.Unlock()

		cur, ok := sub.cursors[id]
		if !ok {
			cur = &subCursor{}
			sub.cursors[id] = cur
		}
		// Hard `ack`-window backpressure: pause downstream push if unacked bytes >= 256 KiB!
		if cur.sentOffset > cur.ackedOffset && (cur.sentOffset-cur.ackedOffset) >= MaxUnackedWindow {
			continue
		}
		budget := MaxUnackedWindow
		if cur.sentOffset > cur.ackedOffset {
			budget = MaxUnackedWindow - int(cur.sentOffset-cur.ackedOffset)
		}
		chunk, endOff := ms.ring.ReadDelta(cur.sentOffset, min(budget, 64*1024))
		if len(chunk) > 0 {
			cur.sentOffset = endOff
			frames = append(frames, pendingOutputFrame{
				sessionID: id,
				chunk:     chunk,
				endOffset: endOff,
			})
		}
	}
	return frames
}
