package daemon

import (
	"net/url"
	"runtime"
	"strings"
)

// VTScanner is a zero-allocation streaming state machine that extracts OSC 0/2 window titles
// and OSC 7 / OSC 9;9 working directory notifications without allocating per byte.
type VTScanner struct {
	state  uint8 // 0=ground, 1=esc, 2=osc, 3=osc_esc
	oscBuf [512]byte
	oscLen int
}

const (
	vtGround = 0
	vtEsc    = 1
	vtOsc    = 2
	vtOscEsc = 3
)

func (s *VTScanner) Feed(chunk []byte, onMeta func(title string, cwd string)) {
	var latestTitle, latestCwd string
	for i := 0; i < len(chunk); i++ {
		b := chunk[i]
		switch s.state {
		case vtGround:
			if b == 0x1b {
				s.state = vtEsc
			}
		case vtEsc:
			if b == ']' {
				s.state = vtOsc
				s.oscLen = 0
			} else {
				s.state = vtGround
			}
		case vtOsc:
			if b == 0x07 { // BEL terminator
				t, c := parseOSCPayload(s.oscBuf[:s.oscLen])
				if t != "" {
					latestTitle = t
				}
				if c != "" {
					latestCwd = c
				}
				s.state = vtGround
			} else if b == 0x1b {
				s.state = vtOscEsc
			} else if s.oscLen < len(s.oscBuf) {
				s.oscBuf[s.oscLen] = b
				s.oscLen++
			} else {
				// Oversized OSC (e.g. OSC 52 clipboard) -> drop back to ground safely!
				s.state = vtGround
			}
		case vtOscEsc:
			if b == '\\' { // ST (`ESC \`) terminator
				t, c := parseOSCPayload(s.oscBuf[:s.oscLen])
				if t != "" {
					latestTitle = t
				}
				if c != "" {
					latestCwd = c
				}
			}
			s.state = vtGround
		}
	}
	if (latestTitle != "" || latestCwd != "") && onMeta != nil {
		onMeta(latestTitle, latestCwd)
	}
}

func parseOSCPayload(raw []byte) (title string, cwd string) {
	str := string(raw)
	semi := strings.IndexByte(str, ';')
	if semi <= 0 {
		return "", ""
	}
	code := str[:semi]
	rest := str[semi+1:]
	switch code {
	case "0", "2":
		trimmed := strings.TrimSpace(rest)
		if trimmed != "" {
			return trimmed, ""
		}
	case "9":
		// ConPTY / Windows Terminal `OSC 9;9;<path>`
		if after, ok := strings.CutPrefix(rest, "9;"); ok {
			p := strings.Trim(strings.TrimSpace(after), `"`)
			if p != "" {
				return "", p
			}
		}
	case "7":
		// `OSC 7;file://hostname/C:/path`
		if u, err := url.Parse(strings.TrimSpace(rest)); err == nil && u.Scheme == "file" {
			p := u.Path
			if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
				p = strings.ReplaceAll(p[1:], "/", `\`)
			}
			if p != "" {
				return "", p
			}
		}
	}
	return "", ""
}
