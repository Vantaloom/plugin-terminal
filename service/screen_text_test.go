package service

import (
	"strings"
	"testing"
)

func screenOf(t *testing.T, cols, rows int, stream string) *textScreen {
	t.Helper()
	s := newTextScreen(cols, rows)
	s.feed([]byte(stream), -1)
	return s
}

func historyText(s *textScreen) string {
	lines, _ := s.linesFrom(0)
	return strings.Join(lines, "\n")
}

func TestScreenTextShowsWhatAPersonSees(t *testing.T) {
	cases := []struct {
		name   string
		stream string
		want   string
	}{
		{"plain lines", "PS C:\\> echo hi\r\nhi\r\nPS C:\\> ", "PS C:\\> echo hi\nhi\nPS C:\\>"},
		{"a progress bar overwrites itself", "downloading  10%\rdownloading  55%\rdownloading 100%\r\ndone\r\n", "downloading 100%\ndone"},
		{"colours are dropped", "\x1b[31mred\x1b[0m \x1b[1;32mgreen\x1b[m\r\n", "red green"},
		{"erase to end of line", "abcdef\r\x1b[Kxy\r\n", "xy"},
		{"backspace then overwrite", "abc\x08\x08XY\r\n", "aXY"},
		{"titles and other strings are swallowed", "\x1b]0;my title\x07\x1b]7;file://h/C:/x\x1b\\ok\r\n", "ok"},
		{"absolute repaint (ConPTY)", "\x1b[2J\x1b[1;1Hfirst\x1b[2;1Hsecond\x1b[1;6H!", "first!\nsecond"},
		{"wide characters take two cells", "你好ab\r\n", "你好ab"},
		{"tabs move to the next stop", "a\tb\r\n", "a       b"},
		{"insert and delete characters", "abcdef\r\x1b[2C\x1b[2P\r\n", "abef"},
		{"long lines wrap at the width", "abcdefghij\r\n", "abcdefgh\nij"},
	}
	for _, tc := range cases {
		s := screenOf(t, 8, 6, tc.stream)
		if tc.name != "long lines wrap at the width" {
			s = screenOf(t, 40, 6, tc.stream)
		}
		if got := historyText(s); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestScreenTextKeepsScrolledLinesAndHidesTheAlternateScreen(t *testing.T) {
	var b strings.Builder
	for i := range 10 {
		b.WriteString("line ")
		b.WriteByte(byte('0' + i))
		b.WriteString("\r\n")
	}
	s := screenOf(t, 20, 4, b.String())
	lines, first := s.linesFrom(0)
	if first != 0 || len(lines) != 10 || lines[0] != "line 0" || lines[9] != "line 9" {
		t.Fatalf("scrollback: first %d, %q", first, lines)
	}

	// A full-screen program draws on the alternate screen; leaving it brings the shell's screen back unchanged.
	s.feed([]byte("\x1b[?1049h\x1b[H\x1b[2Jvim buffer"), -1)
	if !s.altActive || strings.Join(s.screenLines(), "|") != "vim buffer" {
		t.Fatalf("alt screen: %v %q", s.altActive, s.screenLines())
	}
	s.feed([]byte("\x1b[?1049lprompt> "), -1)
	if s.altActive {
		t.Fatal("still on the alternate screen")
	}
	if got := historyText(s); strings.Contains(got, "vim buffer") || !strings.HasSuffix(got, "prompt>") {
		t.Fatalf("after the full-screen program: %q", got)
	}
}

func TestRenderTerminalTextGivesWhatIsNewSinceTheLastRead(t *testing.T) {
	first := "PS C:\\> "
	stream := first + "npm test\r\n  ok 1\r\n  ok 2\r\nPS C:\\> "
	// The reader last saw the prompt: the new part starts at the prompt line (with the command typed on it).
	r := renderTerminalText([]byte(stream), uint64(len(stream)), 80, 24, "new", uint64(len(first)), true)
	if r.Text != "PS C:\\> npm test\n  ok 1\n  ok 2\nPS C:\\>" || r.OlderOutputLost {
		t.Fatalf("new: %+v", r)
	}
	// Nothing new: the cursor's line only.
	r = renderTerminalText([]byte(stream), uint64(len(stream)), 80, 24, "new", uint64(len(stream)), true)
	if r.Text != "PS C:\\>" {
		t.Fatalf("nothing new: %q", r.Text)
	}
	// Never read: everything kept.
	r = renderTerminalText([]byte(stream), uint64(len(stream)), 80, 24, "new", 0, false)
	if !strings.HasPrefix(r.Text, "PS C:\\> npm test") {
		t.Fatalf("first read: %q", r.Text)
	}
	// The screen now.
	r = renderTerminalText([]byte("\x1b[?1049h\x1b[Htop - 12:00"), 30, 80, 24, "new", 0, true)
	if !r.AltScreen || r.Text != "top - 12:00" || r.Note == "" {
		t.Fatalf("full-screen program: %+v", r)
	}
}

// Once the ring wrapped, the snapshot starts with a reset that is not part of the stream; offsets count the stream.
func TestRenderTerminalTextOffsetsInAWrappedRing(t *testing.T) {
	body := "old tail\r\nPS> build\r\nbuilt\r\nPS> "
	screen := "\x1bc" + body
	writeOffset := uint64(1_000_000)
	start := writeOffset - uint64(len(body))
	promptAt := start + uint64(strings.Index(body, "PS> build"))
	r := renderTerminalText([]byte(screen), writeOffset, 80, 24, "new", promptAt, true)
	if r.Text != "PS> build\nbuilt\nPS>" || r.OlderOutputLost {
		t.Fatalf("wrapped: %+v", r)
	}
	// The reader is behind what the ring still keeps: all of it, marked as partly lost.
	r = renderTerminalText([]byte(screen), writeOffset, 80, 24, "new", start-10, true)
	if !r.OlderOutputLost || !strings.HasPrefix(r.Text, "old tail") {
		t.Fatalf("behind the ring: %+v", r)
	}
	// The daemon restarted (positions start over): everything kept is new.
	r = renderTerminalText([]byte(body), uint64(len(body)), 80, 24, "new", writeOffset, true)
	if !strings.HasPrefix(r.Text, "old tail") {
		t.Fatalf("after a daemon restart: %q", r.Text)
	}
}

func TestCapTerminalLinesKeepsTheEnd(t *testing.T) {
	lines := make([]string, 250)
	for i := range lines {
		lines[i] = "x"
	}
	lines[249] = "last"
	text, omitted := capTerminalLines(lines)
	if omitted != 50 || !strings.HasSuffix(text, "last") || strings.Count(text, "\n") != terminalReadMaxLines-1 {
		t.Fatalf("omitted %d, %d lines", omitted, strings.Count(text, "\n")+1)
	}
	long := []string{strings.Repeat("a", terminalReadMaxBytes), "tail"}
	text, omitted = capTerminalLines(long)
	if text != "tail" || omitted != 1 {
		t.Fatalf("bytes cap: %q %d", text, omitted)
	}
}

func TestTerminalInputBytes(t *testing.T) {
	got, err := terminalInputBytes("ls", []string{"Tab", "ctrl+c", "Up", "Page Up"}, true)
	if err != nil || string(got) != "ls\t\x03\x1b[A\x1b[5~\r" {
		t.Fatalf("got %q %v", got, err)
	}
	if _, err := terminalInputBytes("", []string{"Hyper+Q"}, false); err == nil {
		t.Fatal("an unknown key must be refused")
	}
	if _, err := terminalInputBytes("", nil, false); err == nil {
		t.Fatal("nothing to type must be refused")
	}
}
