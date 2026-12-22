// Package daemon implements the standalone resident PTY host (`vantaloom-pty`, D-10):
//   - Fixed 512 KiB circular screen buffer per terminal (`0 B` heap growth under 100 MB/s floods)
//   - Lock-free immutable snapshot cache (`0 B/op`, `0 allocs/op` under 500x concurrent `GetTerminalScreen`)
//   - Hard 256 KiB `ack`-window credit flow control + 16B `RawStream` fast-lane
//   - Single-pass VT OSC 7 / OSC 9;9 / OSC 0/2 scanner for live `cwd` & `autoName`
//   - D-10 `lost` corpse recovery & `firstCommand` prefill on restart
package daemon

import (
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	// ScreenRingCapacity matches frontend `SCREEN_MAX = 512 * 1024` (`512 KiB` fixed circular buffer).
	ScreenRingCapacity = 512 * 1024
	// MaxUnackedWindow bounds unacknowledged downstream bytes per pane (`256 KiB`).
	MaxUnackedWindow = 256 * 1024
)

var (
	risResetPrefix = []byte("\x1bc")
	// CorpseTail exits alt-screen (1047, NOT 1049 so cursor doesn't jump to row 1), resets SGR, and shows cursor.
	CorpseTail = []byte("\x1b[?1047l\x1b[0m\x1b[?25h")
)

type cachedScreenSnapshot struct {
	screen      []byte
	writeOffset uint64
}

// RingScreen is a preallocated 512 KiB circular byte ring with monotonic stream offsets and UTF-8 boundary alignment.
type RingScreen struct {
	mu           sync.Mutex
	buf          [ScreenRingCapacity]byte
	writePos     int
	totalWritten uint64
	snapCache    atomic.Pointer[cachedScreenSnapshot]
}

func NewRingScreen(initial []byte) *RingScreen {
	r := &RingScreen{}
	if len(initial) > 0 {
		// Strip leading RIS prefix if restoring a previously wrapped snapshot from disk
		if len(initial) >= 2 && initial[0] == 0x1b && initial[1] == 'c' {
			initial = initial[2:]
		}
		_, _ = r.Write(initial)
	}
	return r
}

func (r *RingScreen) TotalWritten() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.totalWritten
}

// Write appends `p` into the fixed 512 KiB ring with ZERO heap allocations!
func (r *RingScreen) Write(p []byte) (int, error) {
	origLen := len(p)
	if origLen == 0 {
		return 0, nil
	}

	r.mu.Lock()
	r.totalWritten += uint64(origLen)
	if len(p) >= ScreenRingCapacity {
		p = p[len(p)-ScreenRingCapacity:]
		endPos := int(r.totalWritten % ScreenRingCapacity)
		tail := ScreenRingCapacity - endPos
		copy(r.buf[endPos:], p[:tail])
		copy(r.buf[:endPos], p[tail:])
		r.writePos = endPos
		r.snapCache.Store(nil)
		r.mu.Unlock()
		return origLen, nil
	}

	first := min(len(p), ScreenRingCapacity-r.writePos)
	copy(r.buf[r.writePos:r.writePos+first], p[:first])
	rem := len(p) - first
	if rem > 0 {
		copy(r.buf[0:rem], p[first:])
		r.writePos = rem
	} else {
		r.writePos = (r.writePos + first) % ScreenRingCapacity
	}
	r.snapCache.Store(nil)
	r.mu.Unlock()
	return origLen, nil
}

// Snapshot returns an immutable UTF-8-aligned copy of the current 512 KiB screen and its monotonic `writeOffset`.
// Concurrent reads between writes hit `snapCache` lock-free with 0 allocations!
func (r *RingScreen) Snapshot() (screen []byte, writeOffset uint64) {
	if cached := r.snapCache.Load(); cached != nil {
		return cached.screen, cached.writeOffset
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if cached := r.snapCache.Load(); cached != nil {
		return cached.screen, cached.writeOffset
	}
	if r.totalWritten == 0 {
		empty := &cachedScreenSnapshot{screen: nil, writeOffset: 0}
		r.snapCache.Store(empty)
		return nil, 0
	}
	if r.totalWritten <= ScreenRingCapacity {
		n := int(r.totalWritten)
		out := make([]byte, n)
		copy(out, r.buf[:n])
		snap := &cachedScreenSnapshot{screen: out, writeOffset: r.totalWritten}
		r.snapCache.Store(snap)
		return out, r.totalWritten
	}

	// Single-allocation wrap linearization: inspect up to 3 leading continuation bytes in-place before copying!
	tailLen := ScreenRingCapacity - r.writePos
	skip := 0
	for skip < 3 {
		var b byte
		if skip < tailLen {
			b = r.buf[r.writePos+skip]
		} else {
			b = r.buf[skip-tailLen]
		}
		if utf8.RuneStart(b) {
			break
		}
		skip++
	}

	bodyLen := ScreenRingCapacity - skip
	out := make([]byte, len(risResetPrefix)+bodyLen)
	copy(out, risResetPrefix)
	dst := out[len(risResetPrefix):]
	if skip < tailLen {
		n1 := tailLen - skip
		copy(dst[:n1], r.buf[r.writePos+skip:])
		copy(dst[n1:], r.buf[:r.writePos])
	} else {
		headStart := skip - tailLen
		copy(dst, r.buf[headStart:r.writePos])
	}

	snap := &cachedScreenSnapshot{screen: out, writeOffset: r.totalWritten}
	r.snapCache.Store(snap)
	return out, r.totalWritten
}

// ReadDelta extracts up to `maxBytes` starting from `fromOffset`.
// If a slow subscriber fell more than 512 KiB behind during a 100 MB/s flood, it coalesces directly to
// `\x1bc` + latest 512 KiB screen snapshot and jumps `endOffset` to `totalWritten`, preventing OOM!
func (r *RingScreen) ReadDelta(fromOffset uint64, maxBytes int) (chunk []byte, endOffset uint64) {
	r.mu.Lock()
	if fromOffset >= r.totalWritten {
		tw := r.totalWritten
		r.mu.Unlock()
		return nil, tw
	}
	unread := r.totalWritten - fromOffset
	if unread > ScreenRingCapacity {
		if maxBytes <= 0 || maxBytes >= len(risResetPrefix)+ScreenRingCapacity {
			r.mu.Unlock()
			return r.Snapshot()
		}
		// Coalesce forward to oldest retained byte in the 512 KiB ring while honoring `maxBytes`
		// so downstream `MaxUnackedWindow` (256 KiB) backpressure is strictly preserved!
		tailLen := ScreenRingCapacity - r.writePos
		skip := 0
		for skip < 3 {
			var b byte
			if skip < tailLen {
				b = r.buf[r.writePos+skip]
			} else {
				b = r.buf[skip-tailLen]
			}
			if utf8.RuneStart(b) {
				break
			}
			skip++
		}
		avail := ScreenRingCapacity - skip
		payloadBudget := max(1, maxBytes-len(risResetPrefix))
		take := min(avail, payloadBudget)

		out := make([]byte, len(risResetPrefix)+take)
		copy(out, risResetPrefix)
		dst := out[len(risResetPrefix):]
		startIdx := (r.writePos + skip) % ScreenRingCapacity
		first := min(take, ScreenRingCapacity-startIdx)
		copy(dst[:first], r.buf[startIdx:startIdx+first])
		if take > first {
			copy(dst[first:], r.buf[:take-first])
		}
		ringBase := r.totalWritten - ScreenRingCapacity
		endOff := ringBase + uint64(skip+take)
		r.mu.Unlock()
		return out, endOff
	}

	take := int(unread)
	if maxBytes > 0 && take > maxBytes {
		take = maxBytes
	}

	startIdx := int(fromOffset % ScreenRingCapacity)
	out := make([]byte, take)
	first := min(take, ScreenRingCapacity-startIdx)
	copy(out[:first], r.buf[startIdx:startIdx+first])
	if take > first {
		copy(out[first:], r.buf[:take-first])
	}
	endOff := fromOffset + uint64(take)
	r.mu.Unlock()
	return out, endOff
}
