package daemon

import (
	"bytes"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/rawstream"
	"vantaloom.dev/proto/vtcodec"
)

const (
	rawStreamWSMaxMessageBytes = 32 << 20
	// RFC 6455 control frames allow at most 125 bytes total (2-byte close code + <=123-byte UTF-8 reason).
	rawStreamWSMaxCloseReasonBytes = 120
	rawStreamWSWriteTimeout        = 15 * time.Second
	rawStreamWSPingPeriod          = 25 * time.Second
	rawStreamWSPongWait            = 75 * time.Second
)

// TruncateWSCloseReason (exported for unit tests, P1-04) truncates a close reason cleanly on a UTF-8 rune boundary
// so `websocket.FormatCloseMessage` never exceeds the RFC 6455 125-byte control-frame cap.
func TruncateWSCloseReason(reason string) string {
	if len(reason) <= rawStreamWSMaxCloseReasonBytes {
		return reason
	}
	cut := rawStreamWSMaxCloseReasonBytes
	for cut > 0 && !utf8.RuneStart(reason[cut]) {
		cut--
	}
	return reason[:cut]
}

// newWebSocketRawStreamHandler upgrades `/vantaloom.pty.v1.TerminalSessionsService/RawStreamWS` using
// gorilla/websocket so fragmented RFC 6455 client messages (e.g. >128 KB Chromium terminal pastes split across
// continuation frames with interleaved Pings) are reassembled into whole binary messages before decoding 16-byte
// `RawStream` frames.
func (d *Daemon) newWebSocketRawStreamHandler() http.Handler {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ws, err := upgrader.Upgrade(w, req, nil)
		if err != nil {
			return
		}
		d.handleWebSocketRawStream(ws, req.URL.Query().Get("sub"))
	})
}

func closeRawStreamWSProtocolError(ws *websocket.Conn, code int, reason string) {
	safeReason := TruncateWSCloseReason(reason)
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, safeReason), time.Now().Add(time.Second))
}

// handleWebSocketRawStream serves browser full-duplex 16-byte `RawStream` binary frames over WebSocket.
func (d *Daemon) handleWebSocketRawStream(ws *websocket.Conn, subscriberID string) {
	ws.SetReadLimit(rawStreamWSMaxMessageBytes)
	_ = ws.SetReadDeadline(time.Now().Add(rawStreamWSPongWait))
	ws.SetPongHandler(func(string) error {
		return ws.SetReadDeadline(time.Now().Add(rawStreamWSPongWait))
	})

	sub, snap := d.registerSub(subscriberID)
	defer d.unregisterSub(sub)

	doneCh := make(chan struct{})
	defer func() {
		_ = ws.Close()
		<-doneCh
	}()

	go func() {
		defer close(doneCh)
		for {
			msgType, rawMsg, err := ws.ReadMessage()
			if err != nil {
				return
			}
			_ = ws.SetReadDeadline(time.Now().Add(rawStreamWSPongWait))
			if msgType != websocket.BinaryMessage {
				closeRawStreamWSProtocolError(ws, websocket.CloseUnsupportedData, "pty rawstream expects binary messages")
				_ = ws.Close()
				return
			}
			r := bytes.NewReader(rawMsg)
			var scratch []byte
			for r.Len() > 0 {
				hdr, payload, err := rawstream.ReadFrameInto(r, rawstream.DefaultMaxPayloadBytes, scratch)
				if cap(payload) > cap(scratch) {
					scratch = payload[:0]
				}
				if err != nil {
					closeRawStreamWSProtocolError(ws, websocket.CloseProtocolError, fmt.Sprintf("malformed pty rawstream frame: %v", err))
					_ = ws.Close()
					return
				}
				d.dispatchIncomingRawFrame(sub, uint8(hdr.SeqOrAck), payload)
			}
		}
	}()

	codec := vtcodec.Codec{}
	var outPacket bytes.Buffer

	sendRawPacket := func(h rawstream.Header, payload []byte) error {
		outPacket.Reset()
		if err := rawstream.WriteFrame(&outPacket, h, payload); err != nil {
			return err
		}
		_ = ws.SetWriteDeadline(time.Now().Add(rawStreamWSWriteTimeout))
		return ws.WriteMessage(websocket.BinaryMessage, outPacket.Bytes())
	}

	writeMeta := func(ev *ptyv1.StreamTerminalEventsResponse) error {
		b, err := codec.Marshal(ev)
		if err != nil {
			return err
		}
		return sendRawPacket(rawstream.Header{
			Qos:      rawstream.QosP1Control,
			Type:     rawstream.FrameData,
			StreamID: 1,
			SeqOrAck: uint32(RawOpMetaEvent),
		}, b)
	}

	if err := writeMeta(&ptyv1.StreamTerminalEventsResponse{
		Kind:     ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SNAPSHOT,
		Snapshot: snap,
	}); err != nil {
		return
	}

	pingTicker := time.NewTicker(rawStreamWSPingPeriod)
	defer pingTicker.Stop()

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
			if err := sendRawPacket(rawstream.Header{
				Qos:      rawstream.QosP2Throughput,
				Type:     rawstream.FrameData,
				StreamID: 1,
				SeqOrAck: uint32(RawOpOutput),
			}, encodeRawOutputPayload(&frameBuf, fr)); err != nil {
				return
			}
		}
		if len(frames) > 0 {
			continue
		}

		select {
		case <-doneCh:
			return
		case <-d.rootCtx.Done():
			return
		case <-sub.evictedCh:
			closeRawStreamWSProtocolError(ws, websocket.CloseNormalClosure, "superseded by newer subscriber")
			return
		case <-pingTicker.C:
			if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		case <-sub.wakeCh:
		}
	}
}
