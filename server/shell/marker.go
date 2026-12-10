package shell

import (
	"bytes"
	"strconv"
	"strings"
)

// markerPrefix opens every marker-shaped sequence: ESC ] 6973 ;
var markerPrefix = []byte("\x1b]6973;")

// maxMarkerBytes bounds the body of one marker-shaped sequence. A real one
// is a nonce, a number and a directory; one that grows past this is dropped,
// and what follows is output again rather than held back for ever.
const maxMarkerBytes = 64 * 1024

type markerKind byte

const (
	markerReady    markerKind = 'R'
	markerStarted  markerKind = 'S'
	markerFinished markerKind = 'F'
)

type marker struct {
	kind markerKind
	gen  uint64 // R
	exit int    // F
	cwd  string // R and F
}

// markerParser cuts the PTY's bytes into output and markers. It is a
// byte-level state machine, since a marker can be split across two reads.
//
// Every marker-shaped sequence is removed, valid or not: a marker with
// another nonce, or one that does not parse, is neither output nor a marker.
// A body ends at BEL; a real one never holds another byte below 0x20 (the
// integration spells those \xHH), so any other one — an ESC opening the next
// marker, say — ends a sequence that was not a marker, and is read again.
// Otherwise an unfinished "ESC ] 6973 ;" printed by a program would swallow
// the shell's next real marker.
type markerParser struct {
	nonce string
	// pending holds bytes that may be the start of a marker: a prefix of
	// markerPrefix, then the body until BEL.
	pending []byte
	// inBody: pending holds the whole prefix, and the body follows it.
	inBody bool
}

// feed parses p and calls data for each run of output and onMarker for each
// valid marker, in order. The slices given to data alias p or the parser's
// own buffer, and are valid only during the call.
func (m *markerParser) feed(p []byte, data func([]byte), onMarker func(marker)) {
	for len(p) > 0 {
		if m.inBody {
			end := bytes.IndexFunc(p, func(r rune) bool { return r < 0x20 })
			if end < 0 {
				if !m.appendBody(p) {
					m.reset()
				}
				return
			}
			complete := p[end] == '\a' && m.appendBody(p[:end])
			if complete {
				if mk, ok := parseMarker(m.pending[len(markerPrefix):], m.nonce); ok {
					onMarker(mk)
				}
				p = p[end+1:]
			} else {
				// Dropped; the control byte is read again as what it is.
				p = p[end:]
			}
			m.reset()
			continue
		}

		if len(m.pending) > 0 {
			// A prefix of markerPrefix was left by the last read.
			need := markerPrefix[len(m.pending):]
			n := min(len(need), len(p))
			if !bytes.Equal(p[:n], need[:n]) {
				// Not a marker after all: what was held back is output. Its
				// ESC may still open some other sequence, which is the escape
				// filter's to read.
				held := m.pending
				m.reset()
				data(held)
				continue
			}
			m.pending = append(m.pending, p[:n]...)
			p = p[n:]
			if len(m.pending) == len(markerPrefix) {
				m.inBody = true
			}
			continue
		}

		i := bytes.IndexByte(p, 0x1b)
		if i < 0 {
			data(p)
			return
		}
		if i > 0 {
			data(p[:i])
			p = p[i:]
		}
		// p starts with ESC: is it the start of a marker?
		n := min(len(markerPrefix), len(p))
		if !bytes.Equal(p[:n], markerPrefix[:n]) {
			data(p[:1])
			p = p[1:]
			continue
		}
		m.pending = append(m.pending[:0], p[:n]...)
		p = p[n:]
		if n == len(markerPrefix) {
			m.inBody = true
		}
	}
}

// appendBody adds to the body, and is false when that makes it too long to
// be a marker.
func (m *markerParser) appendBody(p []byte) bool {
	if len(m.pending)+len(p) > len(markerPrefix)+maxMarkerBytes {
		return false
	}
	m.pending = append(m.pending, p...)
	return true
}

func (m *markerParser) reset() {
	m.pending = nil
	m.inBody = false
}

// parseMarker reads a marker's body — what is between "ESC ] 6973 ;" and BEL:
//
//	<nonce>;R;<gen>;<cwd>
//	<nonce>;S
//	<nonce>;F;<exit>;<cwd>
//
// <cwd> is the last field, so it may hold ';'.
func parseMarker(body []byte, nonce string) (marker, bool) {
	s := string(body)
	got, rest, ok := strings.Cut(s, ";")
	if !ok || nonce == "" || got != nonce {
		return marker{}, false
	}
	kind, rest, _ := strings.Cut(rest, ";")
	switch kind {
	case "S":
		return marker{kind: markerStarted}, rest == ""
	case "R":
		genText, cwd, ok := strings.Cut(rest, ";")
		if !ok {
			return marker{}, false
		}
		gen, err := strconv.ParseUint(genText, 10, 64)
		if err != nil {
			return marker{}, false
		}
		dir, ok := unescapeCwd(cwd)
		return marker{kind: markerReady, gen: gen, cwd: dir}, ok
	case "F":
		exitText, cwd, ok := strings.Cut(rest, ";")
		if !ok {
			return marker{}, false
		}
		exit, err := strconv.Atoi(exitText)
		if err != nil {
			return marker{}, false
		}
		dir, ok := unescapeCwd(cwd)
		return marker{kind: markerFinished, exit: exit, cwd: dir}, ok
	}
	return marker{}, false
}

// unescapeCwd reverses the integration's escaping: \\ is \, and \xHH is the
// byte HH.
func unescapeCwd(s string) (string, bool) {
	if !strings.Contains(s, `\`) {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		switch {
		case i+1 < len(s) && s[i+1] == '\\':
			b.WriteByte('\\')
			i++
		case i+3 < len(s) && s[i+1] == 'x':
			v, err := strconv.ParseUint(s[i+2:i+4], 16, 8)
			if err != nil {
				return "", false
			}
			b.WriteByte(byte(v))
			i += 3
		default:
			return "", false
		}
	}
	return b.String(), true
}
