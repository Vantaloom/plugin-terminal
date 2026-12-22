package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/rawstream"
	"vantaloom.dev/proto/vtcodec"
)

func (d *Daemon) StreamTerminalEvents(ctx context.Context, req *connect.Request[ptyv1.StreamTerminalEventsRequest], stream *connect.ServerStream[ptyv1.StreamTerminalEventsResponse]) error {
	sub, snap := d.registerSub(req.Msg.SubscriberId)
	defer d.unregisterSub(sub)

	if err := stream.Send(&ptyv1.StreamTerminalEventsResponse{
		Kind:     ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SNAPSHOT,
		Snapshot: snap,
	}); err != nil {
		return err
	}

	for {
		for {
			select {
			case metaEv := <-sub.metaCh:
				if err := stream.Send(metaEv); err != nil {
					return err
				}
				continue
			default:
			}
			break
		}

		frames := d.drainSubscriberOutput(sub)
		for _, fr := range frames {
			if err := stream.Send(&ptyv1.StreamTerminalEventsResponse{
				Kind:            ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_OUTPUT,
				OutputSessionId: fr.sessionID,
				OutputChunk:     fr.chunk,
				EndOffset:       fr.endOffset,
			}); err != nil {
				return err
			}
		}
		if len(frames) > 0 {
			continue
		}

		select {
		case <-ctx.Done():
			return nil
		case <-d.rootCtx.Done():
			return nil
		case <-sub.evictedCh:
			return nil
		case <-sub.wakeCh:
		}
	}
}

func (d *Daemon) dispatchIncomingRawFrame(sub *subscriber, op uint8, payload []byte) {
	switch op {
	case RawOpInputP0:
		if len(payload) > 2 {
			idLen := int(binary.BigEndian.Uint16(payload[:2]))
			if 2+idLen <= len(payload) {
				sid := string(payload[2 : 2+idLen])
				d.writeInputInternal(sid, payload[2+idLen:])
			}
		}
	case RawOpAckWindow:
		if len(payload) >= 10 {
			idLen := int(binary.BigEndian.Uint16(payload[:2]))
			if 2+idLen+8 <= len(payload) {
				sid := string(payload[2 : 2+idLen])
				ackOff := binary.BigEndian.Uint64(payload[2+idLen : 2+idLen+8])
				_ = d.ackSubscriber(sub, sid, ackOff)
			}
		}
	}
}

func encodeRawOutputPayload(buf *bytes.Buffer, fr pendingOutputFrame) []byte {
	buf.Reset()
	var lenHdr [2]byte
	binary.BigEndian.PutUint16(lenHdr[:], uint16(len(fr.sessionID)))
	_, _ = buf.Write(lenHdr[:])
	_, _ = buf.WriteString(fr.sessionID)
	var offHdr [8]byte
	binary.BigEndian.PutUint64(offHdr[:], fr.endOffset)
	_, _ = buf.Write(offHdr[:])
	_, _ = buf.Write(fr.chunk)
	return buf.Bytes()
}

// handleRawStreamFastLane serves the full-duplex HTTP/2 16-byte fixed-header `RawStream` fast-lane
// between the plugin and the daemon (`0 B` protobuf reflection overhead on hot terminal streams!).
func (d *Daemon) handleRawStreamFastLane(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.vantaloom.rawstream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	sub, snap := d.registerSub(r.Header.Get("X-Vtl-Subscriber-Id"))
	defer d.unregisterSub(sub)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		defer cancel()
		var scratch []byte
		for {
			hdr, payload, err := rawstream.ReadFrameInto(r.Body, rawstream.DefaultMaxPayloadBytes, scratch)
			if cap(payload) > cap(scratch) {
				scratch = payload[:0]
			}
			if err != nil {
				return
			}
			d.dispatchIncomingRawFrame(sub, uint8(hdr.SeqOrAck), payload)
		}
	}()

	codec := vtcodec.Codec{}
	writeMeta := func(ev *ptyv1.StreamTerminalEventsResponse) error {
		b, err := codec.Marshal(ev)
		if err != nil {
			return err
		}
		if err := rawstream.WriteFrame(w, rawstream.Header{
			Qos:      rawstream.QosP1Control,
			Type:     rawstream.FrameData,
			StreamID: 1,
			SeqOrAck: uint32(RawOpMetaEvent),
		}, b); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	if err := writeMeta(&ptyv1.StreamTerminalEventsResponse{
		Kind:     ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SNAPSHOT,
		Snapshot: snap,
	}); err != nil {
		return
	}

	var frameBuf bytes.Buffer
	for {
		for {
			select {
			case metaEv := <-sub.metaCh:
				if err := writeMeta(metaEv); err != nil {
					return
				}
				continue
			default:
			}
			break
		}

		frames := d.drainSubscriberOutput(sub)
		for _, fr := range frames {
			if err := rawstream.WriteFrame(w, rawstream.Header{
				Qos:      rawstream.QosP2Throughput,
				Type:     rawstream.FrameData,
				StreamID: 1,
				SeqOrAck: uint32(RawOpOutput),
			}, encodeRawOutputPayload(&frameBuf, fr)); err != nil {
				return
			}
		}
		if len(frames) > 0 {
			flusher.Flush()
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-d.rootCtx.Done():
			return
		case <-sub.evictedCh:
			return
		case <-sub.wakeCh:
		}
	}
}
