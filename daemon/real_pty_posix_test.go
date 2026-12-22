//go:build linux || darwin

package daemon_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/terminal/daemon"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/rawstream"
	"vantaloom.dev/sdk/go/transport"
)

// TestRealPOSIXDevPtmx160KBFragmentedWebSocketPaste verifies end-to-end >150 KB (163,840 bytes) terminal pastes
// over 4 RFC 6455 continuation fragments + 1 interleaved Ping against a REAL POSIX `/dev/ptmx` PTY (`customSpawner == nil`)
// in BOTH raw TUI mode (`stty raw -echo; head -c 163840 | wc -c`) and canonical shell mode (`wc -c` + 64-byte lines + Ctrl-D).
func TestRealPOSIXDevPtmx160KBFragmentedWebSocketPaste(t *testing.T) {
	const pasteBytes = 163840 // 160 KiB (> 64 KiB Linux tty_buffer ceiling & > 128 KiB Chromium WS fragment threshold)

	runCase := func(t *testing.T, initCmd string, withCtrlDEOF bool) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// Pass nil customSpawner -> genuine proc.StartPTY opening real /dev/ptmx!
		d, err := daemon.New(ctx, t.TempDir(), "tok-real-ptmx", nil)
		if err != nil {
			t.Fatalf("daemon.New: %v", err)
		}
		defer d.Close()

		srv := httptest.NewServer(d.Handler(transport.DefaultHandlerOptions()...))
		defer srv.Close()

		c := dialRawPTYWS(t, srv.URL, "tok-real-ptmx")
		// Drain initial snapshot frame
		if op, _, err := c.readMessage(time.Now().Add(3 * time.Second)); err != nil || op != 0x2 {
			t.Fatalf("initial snapshot frame: op=%x err=%v", op, err)
		}

		created, err := d.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
			Command: initCmd,
		}))
		if err != nil {
			t.Fatalf("CreateTerminalSession: %v", err)
		}
		sid := created.Msg.Session.Id

		ackSession := func(endOff uint64) {
			var ackBody bytes.Buffer
			var hdr2 [2]byte
			binary.BigEndian.PutUint16(hdr2[:], uint16(len(sid)))
			ackBody.Write(hdr2[:])
			ackBody.WriteString(sid)
			var off8 [8]byte
			binary.BigEndian.PutUint64(off8[:], endOff)
			ackBody.Write(off8[:])
			var ackPkt bytes.Buffer
			_ = rawstream.WriteFrame(&ackPkt, rawstream.Header{
				Qos:      rawstream.QosP1Control,
				Type:     rawstream.FrameData,
				StreamID: 1,
				SeqOrAck: uint32(daemon.RawOpAckWindow),
			}, ackBody.Bytes())
			c.writeFrame(t, true, 0x2, ackPkt.Bytes())
		}

		// Wait until the shell child signals READY on /dev/ptmx so stty / wc -c is actively reading stdin.
		var outBuf strings.Builder
		readyDeadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(outBuf.String(), "READY") && time.Now().Before(readyDeadline) {
			op, pkt, rErr := c.readMessage(readyDeadline)
			if rErr != nil {
				t.Fatalf("waiting for READY from real /dev/ptmx (got %q): %v", outBuf.String(), rErr)
			}
			if op != 0x2 {
				continue
			}
			hdr, payload, fErr := rawstream.ReadFrameInto(bytes.NewReader(pkt), rawstream.DefaultMaxPayloadBytes, nil)
			if fErr == nil && uint8(hdr.SeqOrAck) == daemon.RawOpOutput && len(payload) > 10 {
				idLen := int(binary.BigEndian.Uint16(payload[:2]))
				if 2+idLen+8 <= len(payload) {
					endOff := binary.BigEndian.Uint64(payload[2+idLen : 2+idLen+8])
					outBuf.Write(payload[2+idLen+8:])
					ackSession(endOff)
				}
			}
		}
		if !strings.Contains(outBuf.String(), "READY") {
			t.Fatalf("timed out waiting for READY marker on real /dev/ptmx; got %q", outBuf.String())
		}

		// Build 163,840 bytes as 2,560 x 64-byte newline-terminated lines (safe in both raw and ICANON disciplines).
		payload := make([]byte, 0, pasteBytes+1)
		line := []byte(strings.Repeat("V", 63) + "\n")
		for len(payload) < pasteBytes {
			payload = append(payload, line...)
		}
		if len(payload) != pasteBytes {
			t.Fatalf("expected %d bytes, built %d", pasteBytes, len(payload))
		}
		if withCtrlDEOF {
			payload = append(payload, 0x04) // VEOF (Ctrl-D) on empty line after final '\n'
		}

		wsFrame := encodeRawInputFrame(t, sid, payload)
		// Split into 4 RFC 6455 continuation fragments + 1 interleaved Ping control frame
		q1 := len(wsFrame) / 4
		q2 := (len(wsFrame) * 2) / 4
		q3 := (len(wsFrame) * 3) / 4
		c.writeFrame(t, false, 0x2, wsFrame[:q1])
		c.writeFrame(t, false, 0x0, wsFrame[q1:q2])
		c.writeFrame(t, true, 0x9, []byte("ptmx-ping"))
		c.writeFrame(t, false, 0x0, wsFrame[q2:q3])
		c.writeFrame(t, true, 0x0, wsFrame[q3:])

		wantMarker := fmt.Sprintf("COUNT=%d", pasteBytes)
		sawPong := false
		deadline := time.Now().Add(12 * time.Second)
		for !strings.Contains(outBuf.String(), wantMarker) && time.Now().Before(deadline) {
			op, pkt, rErr := c.readMessage(deadline)
			if rErr != nil {
				t.Fatalf("waiting for %s on real /dev/ptmx (sawPong=%v, tail=%q): %v", wantMarker, sawPong, tailStr(outBuf.String(), 240), rErr)
			}
			if op == 0xA && string(pkt) == "ptmx-ping" {
				sawPong = true
				continue
			}
			if op != 0x2 {
				continue
			}
			hdr, framePayload, fErr := rawstream.ReadFrameInto(bytes.NewReader(pkt), rawstream.DefaultMaxPayloadBytes, nil)
			if fErr == nil && uint8(hdr.SeqOrAck) == daemon.RawOpOutput && len(framePayload) > 10 {
				idLen := int(binary.BigEndian.Uint16(framePayload[:2]))
				if 2+idLen+8 <= len(framePayload) {
					endOff := binary.BigEndian.Uint64(framePayload[2+idLen : 2+idLen+8])
					outBuf.Write(framePayload[2+idLen+8:])
					ackSession(endOff)
				}
			}
		}

		if !sawPong {
			t.Fatalf("expected Pong reply to interleaved Ping frame")
		}
		if !strings.Contains(outBuf.String(), wantMarker) {
			t.Fatalf("expected real /dev/ptmx output to contain %q, tail=%q", wantMarker, tailStr(outBuf.String(), 300))
		}
	}

	t.Run("raw_mode_head_wc", func(t *testing.T) {
		runCase(t, "stty raw -echo; printf 'READY\\r\\n'; n=$(head -c 163840 | wc -c | tr -d ' '); printf 'COUNT=%s\\r\\n' \"$n\"", false)
	})

	t.Run("canonical_mode_veof_wc", func(t *testing.T) {
		runCase(t, "stty -echo; printf 'READY\\n'; n=$(wc -c | tr -d ' '); printf 'COUNT=%s\\n' \"$n\"", true)
	})
}

func tailStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[len(s)-maxLen:]
}
