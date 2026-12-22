package daemon_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/terminal/daemon"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/rawstream"
	"vantaloom.dev/sdk/go/proc"
	"vantaloom.dev/sdk/go/transport"
)

// rawPTYWSClient speaks RFC 6455 directly on TCP so tests can fragment a binary WebSocket message into
// continuation frames with interleaved control Pings exactly as Chromium does for >128 KB payloads.
type rawPTYWSClient struct {
	conn net.Conn
	br   *bufio.Reader
}

func dialRawPTYWS(t *testing.T, srvURL, token string) *rawPTYWSClient {
	t.Helper()
	addr := strings.TrimPrefix(srvURL, "http://")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	keyRaw := make([]byte, 16)
	_, _ = rand.Read(keyRaw)
	req, err := http.NewRequest(http.MethodGet, srvURL+"/vantaloom.pty.v1.TerminalSessionsService/RawStreamWS?sub=sub-frag", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(keyRaw))
	if token != "" {
		req.Header.Set("X-Vtl-Pty-Token", token)
	}
	if err := req.Write(conn); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		t.Fatalf("read handshake: %v", err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("handshake status %d", res.StatusCode)
	}
	return &rawPTYWSClient{conn: conn, br: br}
}

func (c *rawPTYWSClient) writeFrame(t *testing.T, fin bool, opcode byte, payload []byte) {
	t.Helper()
	b0 := opcode
	if fin {
		b0 |= 0x80
	}
	hdr := []byte{b0}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 1<<16:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	hdr = append(hdr, mask...)
	body := make([]byte, len(payload))
	for i := range payload {
		body[i] = payload[i] ^ mask[i&3]
	}
	if _, err := c.conn.Write(append(hdr, body...)); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

func (c *rawPTYWSClient) readMessage(deadline time.Time) (opcode byte, payload []byte, err error) {
	_ = c.conn.SetReadDeadline(deadline)
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.br, h[:]); err != nil {
			return 0, nil, err
		}
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, err
			}
			n = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, err
			}
			n = binary.BigEndian.Uint64(ext[:])
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(c.br, buf); err != nil {
			return 0, nil, err
		}
		op := h[0] & 0x0f
		switch op {
		case 0x2, 0x8, 0xA: // binary, close, pong
			return op, buf, nil
		}
	}
}

func encodeRawInputFrame(t *testing.T, sessionID string, data []byte) []byte {
	t.Helper()
	var body bytes.Buffer
	var idLen [2]byte
	binary.BigEndian.PutUint16(idLen[:], uint16(len(sessionID)))
	body.Write(idLen[:])
	body.WriteString(sessionID)
	body.Write(data)

	var pkt bytes.Buffer
	if err := rawstream.WriteFrame(&pkt, rawstream.Header{
		Qos:      rawstream.QosP0Interactive,
		Type:     rawstream.FrameData,
		Flags:    rawstream.FlagUrgent,
		StreamID: 1,
		SeqOrAck: uint32(daemon.RawOpInputP0),
	}, body.Bytes()); err != nil {
		t.Fatalf("encode rawstream input frame: %v", err)
	}
	return pkt.Bytes()
}

// TestRawStreamWSReassemblesFragmentedClientMessages (L11): verifies that RawStreamWS reassembles
// RFC 6455 fragmented binary messages — both a frame split inside the 16-byte RawStream header and a 240 KB
// terminal paste split across 3 fragments with an interleaved Ping control frame — without truncation or loss.
func TestRawStreamWSReassemblesFragmentedClientMessages(t *testing.T) {
	var stdinMu sync.Mutex
	var stdinGot bytes.Buffer

	echoSpawner := func(_ context.Context, _ proc.PTYSpec) (*proc.ManagedPTY, error) {
		outR, outW := io.Pipe()
		inR, inW := io.Pipe()
		var once sync.Once
		stop := func() {
			once.Do(func() {
				_ = outW.Close()
				_ = inR.Close()
			})
		}
		go func() {
			buf := make([]byte, 32*1024)
			for {
				n, err := inR.Read(buf)
				if n > 0 {
					stdinMu.Lock()
					stdinGot.Write(buf[:n])
					stdinMu.Unlock()
					_, _ = outW.Write(buf[:n])
				}
				if err != nil {
					return
				}
			}
		}()
		return proc.NewSyntheticPTY(outR, inW, stop), nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, err := daemon.New(ctx, t.TempDir(), "tok-test", echoSpawner)
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	defer d.Close()

	created, err := d.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{}))
	if err != nil {
		t.Fatalf("CreateTerminalSession: %v", err)
	}
	sid := created.Msg.Session.Id

	srv := httptest.NewServer(d.Handler(transport.DefaultHandlerOptions()...))
	defer srv.Close()

	c := dialRawPTYWS(t, srv.URL, "tok-test")

	// Drain initial snapshot meta frame
	if op, _, err := c.readMessage(time.Now().Add(3 * time.Second)); err != nil || op != 0x2 {
		t.Fatalf("expected initial binary snapshot frame, got op=%x err=%v", op, err)
	}

	// 1. Cut right inside the 16-byte RawStream header (byte 7): previously x/net/websocket delivered a 7-byte
	// message that failed header read and dropped both fragments.
	small := []byte("hello-header-split\n")
	smallFrame := encodeRawInputFrame(t, sid, small)
	c.writeFrame(t, false, 0x2, smallFrame[:7])
	c.writeFrame(t, true, 0x0, smallFrame[7:])

	// 2. A 240 KB terminal paste split into 3 WebSocket frames with an interleaved RFC 6455 Ping frame.
	bigPaste := make([]byte, 240*1024)
	for i := range bigPaste {
		bigPaste[i] = byte('A' + (i % 26))
	}
	bigFrame := encodeRawInputFrame(t, sid, bigPaste)
	c.writeFrame(t, false, 0x2, bigFrame[:31881])
	c.writeFrame(t, true, 0x9, []byte("ping-mid-paste"))
	c.writeFrame(t, false, 0x0, bigFrame[31881:98304])
	c.writeFrame(t, true, 0x0, bigFrame[98304:])

	wantAll := append(append([]byte(nil), small...), bigPaste...)

	sawPong := false
	var echoed bytes.Buffer
	deadline := time.Now().Add(5 * time.Second)
	for echoed.Len() < len(wantAll) && time.Now().Before(deadline) {
		op, pkt, rErr := c.readMessage(deadline)
		if rErr != nil {
			t.Fatalf("readMessage while waiting for echoed output (%d/%d bytes): %v", echoed.Len(), len(wantAll), rErr)
		}
		if op == 0xA && string(pkt) == "ping-mid-paste" {
			sawPong = true
			continue
		}
		if op != 0x2 {
			continue
		}
		hdr, payload, fErr := rawstream.ReadFrameInto(bytes.NewReader(pkt), rawstream.DefaultMaxPayloadBytes, nil)
		if fErr != nil {
			t.Fatalf("decode server rawstream frame: %v", fErr)
		}
		if uint8(hdr.SeqOrAck) == daemon.RawOpOutput && len(payload) > 10 {
			idLen := int(binary.BigEndian.Uint16(payload[:2]))
			if 2+idLen+8 <= len(payload) {
				chunk := payload[2+idLen+8:]
				endOff := binary.BigEndian.Uint64(payload[2+idLen : 2+idLen+8])
				echoed.Write(chunk)

				// Send RawOpAckWindow so 256 KiB backpressure window advances cleanly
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
		}
	}

	if !sawPong {
		t.Fatalf("expected Pong reply to interleaved Ping frame")
	}
	stdinMu.Lock()
	gotStdin := append([]byte(nil), stdinGot.Bytes()...)
	stdinMu.Unlock()
	if !bytes.Equal(gotStdin, wantAll) {
		t.Fatalf("PTY stdin byte mismatch: got %d bytes, want %d bytes", len(gotStdin), len(wantAll))
	}
	if !bytes.Equal(echoed.Bytes(), wantAll) {
		t.Fatalf("WebSocket echoed output mismatch: got %d bytes, want %d bytes", echoed.Len(), len(wantAll))
	}
}

func TestRawStreamWSClosesOnMalformedFrame(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, err := daemon.New(ctx, t.TempDir(), "", nil)
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	defer d.Close()

	srv := httptest.NewServer(d.Handler(transport.DefaultHandlerOptions()...))
	defer srv.Close()

	c := dialRawPTYWS(t, srv.URL, "")
	if op, _, err := c.readMessage(time.Now().Add(3 * time.Second)); err != nil || op != 0x2 {
		t.Fatalf("expected initial snapshot frame, got op=%x err=%v", op, err)
	}

	// Send garbage binary payload (< 16-byte RawStream header) -> must close with 1002 Protocol Error!
	c.writeFrame(t, true, 0x2, []byte{0x01, 0x02, 0x03})
	op, closePayload, err := c.readMessage(time.Now().Add(3 * time.Second))
	if err != nil || op != 0x8 || len(closePayload) < 2 || binary.BigEndian.Uint16(closePayload[:2]) != 1002 {
		t.Fatalf("expected WebSocket Close 1002 (protocol error), got op=%x payload=%x err=%v", op, closePayload, err)
	}
}

func TestTruncateWSCloseReasonFitsRFC6455ControlFrameAndPreservesUTF8(t *testing.T) {
	// Multi-byte UTF-8 reason > 200 bytes must never exceed 120 bytes or split inside a UTF-8 rune (P1-04).
	longReason := "malformed pty rawstream frame: " + strings.Repeat("终端帧解析错误_", 20)
	got := daemon.TruncateWSCloseReason(longReason)
	if len(got) > 120 {
		t.Fatalf("expected truncated close reason <= 120 bytes, got %d", len(got))
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("expected valid UTF-8 boundary without replacement char, got %q", got)
	}
}

func TestDuplicateSubscriberIDEvictsOlderWebSocketCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, err := daemon.New(ctx, t.TempDir(), "", nil)
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	defer d.Close()

	srv := httptest.NewServer(d.Handler(transport.DefaultHandlerOptions()...))
	defer srv.Close()

	c1 := dialRawPTYWS(t, srv.URL, "")
	if op, _, err := c1.readMessage(time.Now().Add(3 * time.Second)); err != nil || op != 0x2 {
		t.Fatalf("c1 initial snapshot: op=%x err=%v", op, err)
	}

	// Second connection with the same `sub=sub-frag` query param evicts c1 cleanly with 1000 Normal Closure.
	c2 := dialRawPTYWS(t, srv.URL, "")
	if op, _, err := c2.readMessage(time.Now().Add(3 * time.Second)); err != nil || op != 0x2 {
		t.Fatalf("c2 initial snapshot: op=%x err=%v", op, err)
	}

	op1, payload1, err1 := c1.readMessage(time.Now().Add(3 * time.Second))
	if err1 != nil || op1 != 0x8 || len(payload1) < 2 || binary.BigEndian.Uint16(payload1[:2]) != 1000 {
		t.Fatalf("expected superseded c1 to receive Close 1000, got op=%x payload=%x err=%v", op1, payload1, err1)
	}
}
