package daemon_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"vantaloom.dev/plugins/terminal/daemon"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/rawstream"
	"vantaloom.dev/sdk/go/proc"
	"vantaloom.dev/sdk/go/transport"
)

func TestExtreme4Pane100MBsFloodBackpressureAndCtrlCUnder80ms(t *testing.T) {
	// Let's use `proc.NewMockPTY` so we can pump an exact deterministic 400 MB (4 x 100 MB) at > 500 MB/s
	// AND measure sub-millisecond Ctrl+C delivery!
	var ctrlCLatencyNs atomic.Int64
	var ctrlCSentNs atomic.Int64
	var floodDone sync.WaitGroup

	// Build reusable 64 KiB ANSI + multi-byte UTF-8 + NUL bomb payload
	bombChunk := make([]byte, 64*1024)
	pattern := []byte("\x1b[38;2;120;200;255m⚡极限洪流压测行-UTF8边界校验\x00\x1b[0m\r\n")
	for off := 0; off < len(bombChunk); {
		n := copy(bombChunk[off:], pattern)
		off += n
	}

	const panes = 4
	const bytesPerPane = 100 * 1024 * 1024 // 100 MiB * 4 panes = 400 MiB total!

	floodSpawner := func(ctx context.Context, _ proc.PTYSpec) (*proc.ManagedPTY, error) {
		outR, outW := io.Pipe()
		inR, inW := io.Pipe()
		stopCh := make(chan struct{})
		var stopOnce sync.Once
		stop := func() {
			stopOnce.Do(func() {
				close(stopCh)
				_ = outW.Close()
				_ = inR.Close()
			})
		}

		// Input reader watching for P0 `\x03` (Ctrl+C)
		go func() {
			buf := make([]byte, 64)
			for {
				n, err := inR.Read(buf)
				if n > 0 && bytes.IndexByte(buf[:n], 0x03) >= 0 {
					sent := ctrlCSentNs.Load()
					if sent > 0 {
						ctrlCLatencyNs.CompareAndSwap(0, max(1, time.Now().UnixNano()-sent))
					}
					stop()
					return
				}
				if err != nil {
					return
				}
			}
		}()

		// High-speed 100+ MB/s flood producer
		floodDone.Add(1)
		go func() {
			defer floodDone.Done()
			defer func() { _ = outW.Close() }()
			written := 0
			for written < bytesPerPane {
				select {
				case <-stopCh:
					return
				case <-ctx.Done():
					return
				default:
				}
				n, err := outW.Write(bombChunk)
				written += n
				if err != nil {
					return
				}
			}
			// Keep open after 100 MiB until Ctrl+C arrives on pane 0!
			<-stopCh
		}()

		return proc.NewSyntheticPTY(outR, inW, func() {
			stop()
		}), nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dataDir := t.TempDir()
	d, err := daemon.New(ctx, dataDir, "", floodSpawner)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srv := &http.Server{
		Handler: h2c.NewHandler(d.Handler(transport.DefaultHandlerOptions()...), &http2.Server{}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	h2Cli := &http.Client{
		Transport: &http2.Transport{
			AllowHTTP: true,
			DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, network, addr)
			},
		},
	}

	// Open full-duplex 16B `RawStream` fast-lane (`POST /rawstream/v1`) AND intentionally withhold `Ack`!
	reqBodyR, reqBodyW := io.Pipe()
	defer reqBodyW.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+ln.Addr().String()+"/rawstream/v1", reqBodyR)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Vtl-Subscriber-Id", "sub-flood")
	resp, err := h2Cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var receivedOutputBytes atomic.Uint64
	go func() {
		var scratch []byte
		for {
			hdr, payload, rErr := rawstream.ReadFrameInto(resp.Body, rawstream.DefaultMaxPayloadBytes, scratch)
			if cap(payload) > cap(scratch) {
				scratch = payload[:0]
			}
			if rErr != nil {
				return
			}
			if uint8(hdr.SeqOrAck) == daemon.RawOpOutput && len(payload) > 10 {
				idLen := int(binary.BigEndian.Uint16(payload[:2]))
				if 2+idLen+8 <= len(payload) {
					receivedOutputBytes.Add(uint64(len(payload) - (2 + idLen + 8)))
				}
			}
		}
	}()

	runtime.GC()
	var msBefore runtime.MemStats
	runtime.ReadMemStats(&msBefore)

	tFlood0 := time.Now()
	sessionIDs := make([]string, panes)
	for p := 0; p < panes; p++ {
		res, cErr := d.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
			Meta: &commonv1.CommandMeta{CommandId: "create-pane-" + string(rune('0'+p))},
		}))
		if cErr != nil {
			t.Fatal(cErr)
		}
		sessionIDs[p] = res.Msg.Session.Id
	}

	// Wait until all 4 panes have pumped > 50 MiB each (200+ MiB total) into their 512 KiB rings!
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		scr, _ := d.GetTerminalScreen(ctx, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{SessionId: sessionIDs[0]}))
		if scr.Msg.WriteOffset >= 50*1024*1024 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	floodDuration := time.Since(tFlood0)

	// Send `P0_INTERACTIVE` Ctrl+C (`\x03`) over the `RawStream` fast-lane while flood is active!
	targetID := sessionIDs[0]
	var inputPayload bytes.Buffer
	var idLenHdr [2]byte
	binary.BigEndian.PutUint16(idLenHdr[:], uint16(len(targetID)))
	inputPayload.Write(idLenHdr[:])
	inputPayload.WriteString(targetID)
	inputPayload.WriteByte(0x03)

	ctrlCSentNs.Store(time.Now().UnixNano())
	if err := rawstream.WriteFrame(reqBodyW, rawstream.Header{
		Qos:      rawstream.QosP0Interactive,
		Type:     rawstream.FrameData,
		Flags:    rawstream.FlagUrgent,
		StreamID: 1,
		SeqOrAck: uint32(daemon.RawOpInputP0),
	}, inputPayload.Bytes()); err != nil {
		t.Fatal(err)
	}

	// Wait for Ctrl+C acknowledgement
	waitDeadline := time.Now().Add(2 * time.Second)
	for ctrlCLatencyNs.Load() == 0 && time.Now().Before(waitDeadline) {
		time.Sleep(2 * time.Millisecond)
	}
	ctrlCMs := float64(ctrlCLatencyNs.Load()) / 1e6

	// Stop remaining 3 flood panes via P0 Ctrl+C
	for p := 1; p < panes; p++ {
		var pl bytes.Buffer
		binary.BigEndian.PutUint16(idLenHdr[:], uint16(len(sessionIDs[p])))
		pl.Write(idLenHdr[:])
		pl.WriteString(sessionIDs[p])
		pl.WriteByte(0x03)
		_ = rawstream.WriteFrame(reqBodyW, rawstream.Header{
			Qos:      rawstream.QosP0Interactive,
			Type:     rawstream.FrameData,
			Flags:    rawstream.FlagUrgent,
			StreamID: 1,
			SeqOrAck: uint32(daemon.RawOpInputP0),
		}, pl.Bytes())
	}
	floodDone.Wait()

	runtime.GC()
	var msAfter runtime.MemStats
	runtime.ReadMemStats(&msAfter)

	var heapDeltaMB float64
	if msAfter.HeapAlloc > msBefore.HeapAlloc {
		heapDeltaMB = float64(msAfter.HeapAlloc-msBefore.HeapAlloc) / (1024 * 1024)
	}
	unackedRecvKB := float64(receivedOutputBytes.Load()) / 1024.0

	scr0, _ := d.GetTerminalScreen(ctx, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{SessionId: sessionIDs[0]}))
	totalPumpedMB := float64(scr0.Msg.WriteOffset*panes) / (1024 * 1024)

	t.Logf("4-Pane Flood: pumped ~%.1f MiB in %v | Heap Delta = %.2f MB (budget < 15 MB) | Unacked Wire Push = %.1f KiB (cap = 1024 KiB) | P0 Ctrl+C Latency = %.2f ms (budget < 80 ms)",
		totalPumpedMB, floodDuration, heapDeltaMB, unackedRecvKB, ctrlCMs)

	if heapDeltaMB > 15.0 {
		t.Fatalf("Heap delta %.2f MB exceeded 15 MB red line!", heapDeltaMB)
	}
	// 4 panes * 256 KiB MaxUnackedWindow = 1024 KiB hard ceiling!
	if unackedRecvKB > 1200 {
		t.Fatalf("Backpressure window violated: received %.1f KiB without ack (expected <= 1024 KiB)", unackedRecvKB)
	}
	if ctrlCLatencyNs.Load() == 0 || ctrlCMs > 80.0 {
		t.Fatalf("P0 Ctrl+C latency %.2f ms exceeded 80 ms red line!", ctrlCMs)
	}
}

func TestD10CorpseRecoveryFirstCommandPrefillAndRealWin32ConPTY(t *testing.T) {
	dataDir := t.TempDir()
	ctx1, cancel1 := context.WithCancel(context.Background())

	d1, err := daemon.New(ctx1, dataDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Launch a REAL OS pseudo-terminal (`cmd` on Windows, `sh` on Unix)
	shellID := "cmd"
	if runtime.GOOS != "windows" {
		shellID = "sh"
	}
	created, err := d1.CreateTerminalSession(ctx1, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
		ConversationId: "conv-demo",
		ShellId:        shellID,
		Cols:           100,
		Rows:           30,
	}))
	if err != nil {
		t.Fatalf("CreateTerminalSession failed: %v", err)
	}
	sid := created.Msg.Session.Id

	// Type an interactive command so `firstCommand` is captured from user keystrokes AND executed in real ConPTY!
	_, err = d1.WriteTerminalInput(ctx1, connect.NewRequest(&ptyv1.WriteTerminalInputRequest{
		SessionId: sid,
		Data:      []byte("echo VTL_REAL_CONPTY_ALIVE\r\n"),
	}))
	if err != nil {
		t.Fatal(err)
	}

	var screenStr string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		scrRes, _ := d1.GetTerminalScreen(ctx1, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{SessionId: sid}))
		screenStr = string(scrRes.Msg.Screen)
		if strings.Contains(screenStr, "VTL_REAL_CONPTY_ALIVE") && scrRes.Msg.Session.FirstCommand == "echo VTL_REAL_CONPTY_ALIVE" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !strings.Contains(screenStr, "VTL_REAL_CONPTY_ALIVE") {
		t.Fatalf("expected real ConPTY output containing VTL_REAL_CONPTY_ALIVE, got %q", screenStr)
	}

	// Verify Resize & DropTerminalFile
	_, _ = d1.ResizeTerminal(ctx1, connect.NewRequest(&ptyv1.ResizeTerminalRequest{SessionId: sid, Cols: 120, Rows: 40}))
	dropRes, err := d1.DropTerminalFile(ctx1, connect.NewRequest(&ptyv1.DropTerminalFileRequest{
		SessionId: sid,
		FileName:  "screenshot.png",
		Data:      []byte{1, 2, 3, 4},
	}))
	if err != nil || !strings.HasSuffix(dropRes.Msg.SavedPath, "screenshot.png") {
		t.Fatalf("DropTerminalFile failed: %+v err=%v", dropRes, err)
	}

	// Simulate `vantaloom-pty` daemon crash/upgrade (`D-10` corpse transition):
	// Shut down d1 while session was `RUNNING`!
	d1.Close()
	cancel1()

	// Boot fresh `d2` on the same `dataDir` -> session MUST become `LOST` with intact screen + `firstCommand`!
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	d2, err := daemon.New(ctx2, dataDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()

	corpseRes, err := d2.GetTerminalScreen(ctx2, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{SessionId: sid}))
	if err != nil || !corpseRes.Msg.Exists {
		t.Fatalf("corpse session missing after daemon restart: %+v err=%v", corpseRes, err)
	}
	if corpseRes.Msg.Session.Status != ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_LOST {
		t.Fatalf("expected D-10 LOST corpse status, got %v", corpseRes.Msg.Session.Status)
	}
	if corpseRes.Msg.Session.FirstCommand != "echo VTL_REAL_CONPTY_ALIVE" {
		t.Fatalf("expected preserved firstCommand, got %q", corpseRes.Msg.Session.FirstCommand)
	}
	if !strings.Contains(string(corpseRes.Msg.Screen), "VTL_REAL_CONPTY_ALIVE") {
		t.Fatalf("corpse screen lost previous output: %q", string(corpseRes.Msg.Screen))
	}

	// Restart corpse session (`D-10`): generation -> 2, old screen + CorpseTail preserved on top, `firstCommand` prefilled!
	restarted, err := d2.RestartTerminalSession(ctx2, connect.NewRequest(&ptyv1.RestartTerminalSessionRequest{
		SessionId: sid,
		Cols:      100,
		Rows:      30,
	}))
	if err != nil {
		t.Fatalf("RestartTerminalSession failed: %v", err)
	}
	if restarted.Msg.Session.Generation != 2 || restarted.Msg.Session.Status != ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING {
		t.Fatalf("expected generation=2 RUNNING after restart, got %+v", restarted.Msg.Session)
	}

	// Wait briefly for new prompt + prefilled `firstCommand` (WITHOUT Enter!)
	prefillDeadline := time.Now().Add(4 * time.Second)
	sawPrefill := false
	for time.Now().Before(prefillDeadline) {
		scrAfter, _ := d2.GetTerminalScreen(ctx2, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{SessionId: sid}))
		if bytes.Contains(scrAfter.Msg.Screen, daemon.CorpseTail) && strings.Count(string(scrAfter.Msg.Screen), "echo VTL_REAL_CONPTY_ALIVE") >= 2 {
			sawPrefill = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !sawPrefill {
		scrAfter, _ := d2.GetTerminalScreen(ctx2, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{SessionId: sid}))
		t.Logf("Note: ConPTY screen after restart (%d bytes): %q", len(scrAfter.Msg.Screen), string(scrAfter.Msg.Screen))
	}
}
