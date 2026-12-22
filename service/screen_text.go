package service

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// screenText replays a terminal's output stream (the pty daemon's ring) on a text-only virtual screen, so an agent reads
// what a person sees (L64): `\r` overwrites, erases, cursor moves, scroll regions, the alternate screen of full-screen
// programs and Windows ConPTY's absolute repaints all land where they land on screen; colours and modes are dropped.
// It covers what shells and common TUIs send: C0 controls, CSI cursor / erase / insert / delete / scroll / region,
// DEC private 47 / 1047 / 1049, ESC 7 / 8 / D / E / M / c, and swallows OSC / DCS / APC strings. Wide characters take
// two cells.

const (
	screenMaxCols       = 1000
	screenMaxRows       = 500
	screenMaxScrollback = 10000
	screenMaxParam      = 9999
	contCell            = rune(-1) // the second cell of a wide character
)

type vtState int

const (
	vtGround vtState = iota
	vtEscape
	vtEscapeSkipOne // ESC ( X, ESC # 8…: one more byte belongs to the sequence
	vtCSI
	vtString       // OSC / DCS / SOS / PM / APC, up to BEL or ST
	vtStringEscape // ESC seen inside a string
)

type textScreen struct {
	cols, rows int
	primary    [][]rune
	alt        [][]rune
	altActive  bool
	scrollback [][]rune
	dropped    int // scrollback lines dropped at the cap (absolute line numbers keep counting)

	cx, cy               int
	savedX, savedY       int
	altSavedX, altSavedY int
	top, bottom          int
	wrapPending          bool

	state  vtState
	params []byte
}

func newTextScreen(cols, rows int) *textScreen {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	cols, rows = min(cols, screenMaxCols), min(rows, screenMaxRows)
	s := &textScreen{cols: cols, rows: rows, bottom: rows - 1}
	s.primary = s.blankLines(rows)
	return s
}

func (s *textScreen) blankLine() []rune { return make([]rune, s.cols) }

func (s *textScreen) blankLines(n int) [][]rune {
	out := make([][]rune, n)
	for i := range out {
		out[i] = s.blankLine()
	}
	return out
}

func (s *textScreen) buf() [][]rune {
	if s.altActive {
		return s.alt
	}
	return s.primary
}

// absCursorLine is the absolute line number (scrollback included) of the primary screen's cursor row.
func (s *textScreen) absCursorLine() int {
	y := s.cy
	if s.altActive {
		y = s.altSavedY
	}
	return s.dropped + len(s.scrollback) + y
}

// feed replays b; markAt (an index into b, or -1) records the cursor's absolute line when the replay reaches it.
func (s *textScreen) feed(b []byte, markAt int) (mark int) {
	mark = -1
	for i := 0; i < len(b); {
		if mark < 0 && markAt >= 0 && i >= markAt {
			mark = s.absCursorLine()
		}
		c := b[i]
		if c < utf8.RuneSelf || s.state != vtGround {
			s.byteIn(c)
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		s.put(r)
		i += size
	}
	if mark < 0 && markAt >= 0 {
		mark = s.absCursorLine()
	}
	return mark
}

func (s *textScreen) byteIn(c byte) {
	switch s.state {
	case vtEscape:
		s.escape(c)
		return
	case vtEscapeSkipOne:
		s.state = vtGround
		return
	case vtCSI:
		switch {
		case c >= 0x40 && c <= 0x7e:
			s.csi(c)
			s.state = vtGround
		case c == 0x1b:
			s.state = vtEscape
		case len(s.params) < 64:
			s.params = append(s.params, c)
		}
		return
	case vtString:
		switch c {
		case 0x07:
			s.state = vtGround
		case 0x1b:
			s.state = vtStringEscape
		}
		return
	case vtStringEscape:
		if c == '\\' {
			s.state = vtGround
		} else {
			s.state = vtString
		}
		return
	}
	switch c {
	case 0x1b:
		s.state = vtEscape
	case '\r':
		s.cx, s.wrapPending = 0, false
	case '\n', 0x0b, 0x0c:
		s.wrapPending = false
		s.lineFeed()
	case 0x08:
		s.wrapPending = false
		if s.cx > 0 {
			s.cx--
		}
	case '\t':
		s.wrapPending = false
		s.cx = min(s.cols-1, (s.cx/8+1)*8)
	default:
		if c >= 0x20 && c < 0x7f {
			s.put(rune(c))
		}
	}
}

func (s *textScreen) escape(c byte) {
	s.state = vtGround
	switch c {
	case '[':
		s.state, s.params = vtCSI, s.params[:0]
	case ']', 'P', 'X', '^', '_':
		s.state = vtString
	case '(', ')', '*', '+', '-', '.', '/', '#', '%', ' ':
		s.state = vtEscapeSkipOne
	case '7':
		s.savedX, s.savedY = s.cx, s.cy
	case '8':
		s.cx, s.cy, s.wrapPending = min(s.savedX, s.cols-1), min(s.savedY, s.rows-1), false
	case 'D':
		s.wrapPending = false
		s.lineFeed()
	case 'E':
		s.cx, s.wrapPending = 0, false
		s.lineFeed()
	case 'M':
		s.wrapPending = false
		if s.cy == s.top {
			s.scrollDown(1)
		} else if s.cy > 0 {
			s.cy--
		}
	case 'c':
		s.reset()
	}
}

func (s *textScreen) reset() {
	s.dropped += len(s.scrollback)
	s.scrollback = nil
	s.primary = s.blankLines(s.rows)
	s.alt, s.altActive = nil, false
	s.cx, s.cy, s.savedX, s.savedY = 0, 0, 0, 0
	s.top, s.bottom, s.wrapPending = 0, s.rows-1, false
}

func (s *textScreen) lineFeed() {
	if s.cy == s.bottom {
		s.scrollUp(1)
		return
	}
	if s.cy < s.rows-1 {
		s.cy++
	}
}

// scrollUp moves the scroll region up n lines; lines leaving the top of a full-height primary screen go to the
// scrollback.
func (s *textScreen) scrollUp(n int) {
	buf := s.buf()
	n = min(n, s.bottom-s.top+1)
	for range n {
		gone := buf[s.top]
		if s.top == 0 && !s.altActive {
			s.scrollback = append(s.scrollback, gone)
			if over := len(s.scrollback) - screenMaxScrollback; over > 0 {
				s.scrollback = s.scrollback[over:]
				s.dropped += over
			}
		}
		copy(buf[s.top:s.bottom], buf[s.top+1:s.bottom+1])
		buf[s.bottom] = s.blankLine()
	}
}

func (s *textScreen) scrollDown(n int) {
	buf := s.buf()
	n = min(n, s.bottom-s.top+1)
	for range n {
		copy(buf[s.top+1:s.bottom+1], buf[s.top:s.bottom])
		buf[s.top] = s.blankLine()
	}
}

func (s *textScreen) put(r rune) {
	w := runeCells(r)
	if w == 0 {
		return
	}
	if s.wrapPending {
		s.cx, s.wrapPending = 0, false
		s.lineFeed()
	}
	if w == 2 && s.cx == s.cols-1 {
		s.cx = 0
		s.lineFeed()
	}
	line := s.buf()[s.cy]
	line[s.cx] = r
	if w == 2 && s.cx+1 < s.cols {
		line[s.cx+1] = contCell
	}
	s.cx += w
	if s.cx >= s.cols {
		s.cx, s.wrapPending = s.cols-1, true
	}
}

// csiParams parses the collected parameter bytes: a leading private marker (? > = <) and the numbers.
func (s *textScreen) csiParams() (private byte, nums []int) {
	p := s.params
	if len(p) > 0 && (p[0] == '?' || p[0] == '>' || p[0] == '=' || p[0] == '<') {
		private, p = p[0], p[1:]
	}
	for _, part := range strings.Split(string(p), ";") {
		part = strings.TrimRight(part, " !\"#$%&'()*+,-./")
		if i := strings.IndexByte(part, ':'); i >= 0 {
			part = part[:i]
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			n = 0
		}
		nums = append(nums, min(n, screenMaxParam))
	}
	return private, nums
}

func param(nums []int, i, def int) int {
	if i < len(nums) && nums[i] > 0 {
		return nums[i]
	}
	return def
}

func (s *textScreen) csi(final byte) {
	private, nums := s.csiParams()
	if len(s.params) > 0 && s.params[len(s.params)-1] >= 0x20 && s.params[len(s.params)-1] <= 0x2f {
		return // an intermediate byte (CSI SP q, CSI ! p…): settings, nothing on screen
	}
	if private != 0 && final != 'h' && final != 'l' {
		return
	}
	n := param(nums, 0, 1)
	buf := s.buf()
	clampX := func(x int) int { return max(0, min(x, s.cols-1)) }
	clampY := func(y int) int { return max(0, min(y, s.rows-1)) }
	switch final {
	case 'A':
		s.cy = clampY(s.cy - n)
	case 'B', 'e':
		s.cy = clampY(s.cy + n)
	case 'C', 'a':
		s.cx = clampX(s.cx + n)
	case 'D':
		s.cx = clampX(s.cx - n)
	case 'E':
		s.cx, s.cy = 0, clampY(s.cy+n)
	case 'F':
		s.cx, s.cy = 0, clampY(s.cy-n)
	case 'G', '`':
		s.cx = clampX(n - 1)
	case 'H', 'f':
		s.cy, s.cx = clampY(param(nums, 0, 1)-1), clampX(param(nums, 1, 1)-1)
	case 'd':
		s.cy = clampY(n - 1)
	case 'J':
		s.eraseDisplay(param(nums, 0, 0))
	case 'K':
		s.eraseLine(buf[s.cy], param(nums, 0, 0))
	case 'X':
		line := buf[s.cy]
		for x := s.cx; x < min(s.cols, s.cx+n); x++ {
			line[x] = 0
		}
	case 'P':
		line := buf[s.cy]
		n = min(n, s.cols-s.cx)
		copy(line[s.cx:], line[s.cx+n:])
		for x := s.cols - n; x < s.cols; x++ {
			line[x] = 0
		}
	case '@':
		line := buf[s.cy]
		n = min(n, s.cols-s.cx)
		copy(line[s.cx+n:], line[s.cx:s.cols-n])
		for x := s.cx; x < s.cx+n; x++ {
			line[x] = 0
		}
	case 'L', 'M':
		if s.cy < s.top || s.cy > s.bottom {
			return
		}
		top := s.top
		s.top = s.cy
		if final == 'L' {
			s.scrollDown(n)
		} else {
			s.scrollUpInPlace(n)
		}
		s.top = top
		s.cx = 0
	case 'S':
		s.scrollUpInPlace(n)
	case 'T':
		if len(nums) <= 1 {
			s.scrollDown(n)
		}
	case 'r':
		top, bottom := param(nums, 0, 1)-1, param(nums, 1, s.rows)-1
		if top < bottom && bottom < s.rows {
			s.top, s.bottom = top, bottom
		} else {
			s.top, s.bottom = 0, s.rows-1
		}
		s.cx, s.cy = 0, 0
	case 's':
		s.savedX, s.savedY = s.cx, s.cy
	case 'u':
		s.cx, s.cy = min(s.savedX, s.cols-1), min(s.savedY, s.rows-1)
	case 'h', 'l':
		if private == '?' {
			for _, mode := range nums {
				if mode == 47 || mode == 1047 || mode == 1049 {
					s.setAlt(final == 'h')
				}
			}
		}
		return
	default:
		return
	}
	s.wrapPending = false
}

// scrollUpInPlace scrolls the region up without feeding the scrollback (SU, DL: content is deleted, not scrolled off).
func (s *textScreen) scrollUpInPlace(n int) {
	buf := s.buf()
	n = min(n, s.bottom-s.top+1)
	for range n {
		copy(buf[s.top:s.bottom], buf[s.top+1:s.bottom+1])
		buf[s.bottom] = s.blankLine()
	}
}

func (s *textScreen) eraseLine(line []rune, mode int) {
	from, to := s.cx, s.cols
	switch mode {
	case 1:
		from, to = 0, s.cx+1
	case 2:
		from, to = 0, s.cols
	}
	for x := from; x < min(to, s.cols); x++ {
		line[x] = 0
	}
}

func (s *textScreen) eraseDisplay(mode int) {
	buf := s.buf()
	switch mode {
	case 0:
		s.eraseLine(buf[s.cy], 0)
		for y := s.cy + 1; y < s.rows; y++ {
			buf[y] = s.blankLine()
		}
	case 1:
		for y := 0; y < s.cy; y++ {
			buf[y] = s.blankLine()
		}
		s.eraseLine(buf[s.cy], 1)
	case 2:
		for y := range buf {
			buf[y] = s.blankLine()
		}
	case 3:
		s.dropped += len(s.scrollback)
		s.scrollback = nil
	}
}

// setAlt enters / leaves the alternate screen; the primary screen and its cursor are as they were when it was entered.
func (s *textScreen) setAlt(on bool) {
	if on == s.altActive {
		return
	}
	if on {
		s.altSavedX, s.altSavedY = s.cx, s.cy
		s.alt = s.blankLines(s.rows)
		s.altActive = true
		return
	}
	s.altActive, s.alt = false, nil
	s.cx, s.cy = s.altSavedX, s.altSavedY
	s.top, s.bottom, s.wrapPending = 0, s.rows-1, false
}

func lineText(line []rune) string {
	var b strings.Builder
	for _, r := range line {
		switch r {
		case contCell:
		case 0:
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// screenLines is the visible screen (the alternate one while a full-screen program has it), trailing blank lines cut.
func (s *textScreen) screenLines() []string {
	out := make([]string, 0, s.rows)
	for _, line := range s.buf() {
		out = append(out, lineText(line))
	}
	return trimTrailingBlank(out)
}

// linesFrom is the primary screen's text from absolute line `from` (scrollback included) to the end, trailing blank
// lines cut; first is the absolute number of the first line given (later than `from` when that scrolled off the cap).
func (s *textScreen) linesFrom(from int) (lines []string, first int) {
	first = max(from, s.dropped)
	all := make([]string, 0, len(s.scrollback)+s.rows)
	for _, line := range s.scrollback {
		all = append(all, lineText(line))
	}
	for _, line := range s.primary {
		all = append(all, lineText(line))
	}
	start := min(first-s.dropped, len(all))
	return trimTrailingBlank(all[start:]), first
}

func trimTrailingBlank(lines []string) []string {
	end := len(lines)
	for end > 0 && lines[end-1] == "" {
		end--
	}
	return lines[:end]
}

// runeCells is how many cells a rune takes: 0 for combining marks and zero-width characters, 2 for East Asian wide and
// fullwidth characters and emoji, 1 otherwise.
func runeCells(r rune) int {
	switch {
	case r < 0x20 || (r >= 0x7f && r < 0xa0):
		return 0
	case r >= 0x300 && r <= 0x36f, r >= 0x200b && r <= 0x200f, r >= 0xfe00 && r <= 0xfe0f, r == 0x20e3:
		return 0
	case r >= 0x1100 && r <= 0x115f,
		r >= 0x2e80 && r <= 0x303e, r >= 0x3041 && r <= 0x33ff,
		r >= 0x3400 && r <= 0x4dbf, r >= 0x4e00 && r <= 0x9fff,
		r >= 0xa000 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe4f,
		r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1f64f, r >= 0x1f900 && r <= 0x1f9ff,
		r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}
