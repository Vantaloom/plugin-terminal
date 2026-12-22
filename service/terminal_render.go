package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
)

func (c *CapabilityHandler) screenOffset(ctx context.Context, client ptyv1connect.TerminalSessionsServiceClient, id string) (uint64, error) {
	res, err := client.GetTerminalScreen(ctx, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{Target: localTarget(), SessionId: id, OffsetOnly: true}))
	if err != nil {
		return 0, fmt.Errorf("terminal %s: %w", id, err)
	}
	if !res.Msg.GetExists() {
		return 0, fmt.Errorf("terminal %s was closed", id)
	}
	return res.Msg.GetWriteOffset(), nil
}

// waitSettled polls the terminal's write position: returns once output past `from` has been quiet for terminalQuietFor,
// when the terminal is no longer running, when it is gone, or at the deadline.
func (c *CapabilityHandler) waitSettled(ctx context.Context, client ptyv1connect.TerminalSessionsServiceClient, id string, from uint64, wait time.Duration) {
	deadline := time.Now().Add(wait)
	last, lastChange := from, time.Time{}
	for {
		res, err := client.GetTerminalScreen(ctx, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{Target: localTarget(), SessionId: id, OffsetOnly: true}))
		if err != nil || !res.Msg.GetExists() {
			return
		}
		now := time.Now()
		if off := res.Msg.GetWriteOffset(); off != last {
			last, lastChange = off, now
		}
		if res.Msg.GetSession().GetStatus() != ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING {
			return
		}
		if !lastChange.IsZero() && now.Sub(lastChange) >= terminalQuietFor {
			return
		}
		if !now.Before(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(terminalPollInterval, time.Until(deadline))):
		}
	}
}

// renderTerminal renders the terminal as text in a mode and moves this conversation's read position to its end.
func (c *CapabilityHandler) renderTerminal(ctx context.Context, client ptyv1connect.TerminalSessionsServiceClient, conv, id, mode string) (*terminalText, error) {
	res, err := client.GetTerminalScreen(ctx, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{Target: localTarget(), SessionId: id}))
	if err != nil {
		return nil, fmt.Errorf("terminal %s: %w", id, err)
	}
	if !res.Msg.GetExists() {
		return nil, fmt.Errorf("terminal %s was closed", id)
	}
	from, seen := c.cursors.get(conv, id)
	r := renderTerminalText(res.Msg.GetScreen(), res.Msg.GetWriteOffset(), int(res.Msg.GetCols()), int(res.Msg.GetRows()), mode, from, seen)
	c.cursors.set(conv, id, res.Msg.GetWriteOffset())
	r.Terminal = viewOf(res.Msg.GetSession(), conv)
	r.Mode = mode
	return r, nil
}

func renderTerminalText(screen []byte, writeOffset uint64, cols, rows int, mode string, from uint64, seen bool) *terminalText {
	prefix := 0
	if uint64(len(screen)) != writeOffset && len(screen) >= 2 && screen[0] == 0x1b && screen[1] == 'c' {
		prefix = 2
	}
	start := writeOffset - min(writeOffset, uint64(len(screen)-prefix))
	out := &terminalText{}
	markAt := -1
	if mode == "new" {
		switch {
		case !seen || from > writeOffset:
			markAt = prefix
		case from < start:
			markAt, out.OlderOutputLost = prefix, true
		default:
			markAt = prefix + int(from-start)
		}
	}
	scr := newTextScreen(cols, rows)
	mark := scr.feed(screen, markAt)

	var lines []string
	switch {
	case mode == "screen" || (mode == "new" && scr.altActive):
		lines = scr.screenLines()
		out.AltScreen = scr.altActive
		if mode == "new" {
			out.Note = "a full-screen program is showing: this is its current screen"
		}
	case mode == "history":
		lines, _ = scr.linesFrom(0)
	default:
		var first int
		lines, first = scr.linesFrom(mark)
		if first > mark {
			out.OlderOutputLost = true
		}
	}
	out.Text, out.OmittedLines = capTerminalLines(lines)
	return out
}

func capTerminalLines(lines []string) (string, int) {
	omitted := 0
	if len(lines) > terminalReadMaxLines {
		omitted = len(lines) - terminalReadMaxLines
		lines = lines[omitted:]
	}
	text := strings.Join(lines, "\n")
	for len(text) > terminalReadMaxBytes && len(lines) > 1 {
		lines = lines[1:]
		omitted++
		text = strings.Join(lines, "\n")
	}
	if len(text) > terminalReadMaxBytes {
		text = text[len(text)-terminalReadMaxBytes:]
	}
	return text, omitted
}

var terminalKeys = map[string]string{
	"enter": "\r", "return": "\r", "tab": "\t", "escape": "\x1b", "esc": "\x1b", "backspace": "\x7f",
	"delete": "\x1b[3~", "up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D",
	"home": "\x1b[H", "end": "\x1b[F", "pageup": "\x1b[5~", "pagedown": "\x1b[6~", "space": " ",
}

func terminalInputBytes(input string, keys []string, submit bool) ([]byte, error) {
	var b strings.Builder
	b.WriteString(input)
	for _, k := range keys {
		name := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(k), " ", ""))
		if seq, ok := terminalKeys[name]; ok {
			b.WriteString(seq)
			continue
		}
		if rest, ok := strings.CutPrefix(name, "ctrl+"); ok && len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z' {
			b.WriteByte(rest[0] - 'a' + 1)
			continue
		}
		return nil, fmt.Errorf("unknown key %q (known: Enter, Tab, Escape, Backspace, Delete, Up, Down, Left, Right, Home, End, PageUp, PageDown, Space, Ctrl+A ... Ctrl+Z)", k)
	}
	if submit {
		b.WriteString("\r")
	}
	if b.Len() == 0 {
		return nil, errors.New("nothing to type: give input, keys or submit")
	}
	return []byte(b.String()), nil
}
