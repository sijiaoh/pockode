package shell

import (
	"reflect"
	"strings"
	"testing"
)

const testNonce = "0123456789abcdef0123456789abcdef"

type markerTrace struct {
	data    strings.Builder
	markers []marker
}

func parseAll(t *testing.T, chunks ...string) *markerTrace {
	t.Helper()
	m := markerParser{nonce: testNonce}
	tr := &markerTrace{}
	for _, c := range chunks {
		m.feed([]byte(c), func(b []byte) { tr.data.Write(b) }, func(mk marker) { tr.markers = append(tr.markers, mk) })
	}
	return tr
}

func TestMarkerParser(t *testing.T) {
	mark := func(body string) string { return "\x1b]6973;" + body + "\a" }
	tests := []struct {
		name    string
		in      string
		data    string
		markers []marker
	}{
		{"plain output", "hello\x1b[31mred", "hello\x1b[31mred", nil},
		{"ready", "a" + mark(testNonce+";R;7;/tmp/x") + "b", "ab", []marker{{kind: markerReady, gen: 7, cwd: "/tmp/x"}}},
		{"started", mark(testNonce + ";S"), "", []marker{{kind: markerStarted}}},
		{"finished with ; in cwd", mark(testNonce + ";F;130;/a;b"), "", []marker{{kind: markerFinished, exit: 130, cwd: "/a;b"}}},
		{"escaped cwd", mark(testNonce + `;R;1;/a\\b\x0ac`), "", []marker{{kind: markerReady, gen: 1, cwd: "/a\\b\nc"}}},
		{"forged nonce is removed", "x" + mark("deadbeef;S") + "y", "xy", nil},
		{"malformed is removed", "x" + mark(testNonce+";R;notanumber;/") + mark(testNonce+";Q") + "y", "xy", nil},
		{"bad escape in cwd is removed", mark(testNonce + `;R;1;/a\q`), "", nil},
		{"other OSC passes to the filter", "\x1b]0;title\a", "\x1b]0;title\a", nil},
		{"near miss passes", "\x1b]6974;x\a\x1b[m", "\x1b]6974;x\a\x1b[m", nil},
		{"ESC ESC marker", "\x1b" + mark(testNonce+";S"), "\x1b", []marker{{kind: markerStarted}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Every split into two reads must parse the same as one read.
			for cut := 0; cut <= len(tt.in); cut++ {
				tr := parseAll(t, tt.in[:cut], tt.in[cut:])
				if got := tr.data.String(); got != tt.data {
					t.Fatalf("cut %d: data = %q, want %q", cut, got, tt.data)
				}
				if !reflect.DeepEqual(tr.markers, tt.markers) {
					t.Fatalf("cut %d: markers = %+v, want %+v", cut, tr.markers, tt.markers)
				}
			}
		})
	}
}

func TestMarkerParserByteAtATime(t *testing.T) {
	in := "out\x1b]6973;" + testNonce + ";F;0;/d\a\x1b]6973;" + testNonce + ";R;2;/d\amore"
	chunks := make([]string, len(in))
	for i := range in {
		chunks[i] = in[i : i+1]
	}
	tr := parseAll(t, chunks...)
	if tr.data.String() != "outmore" || len(tr.markers) != 2 {
		t.Fatalf("data %q markers %+v", tr.data.String(), tr.markers)
	}
}

func TestMarkerParserUnterminated(t *testing.T) {
	prefix := "\x1b]6973;"
	real := prefix + testNonce + ";F;1;/d\a"
	// An unfinished prefix does not swallow the real marker after it.
	tr := parseAll(t, "x"+prefix, real+"y")
	if tr.data.String() != "xy" || len(tr.markers) != 1 || tr.markers[0].kind != markerFinished {
		t.Fatalf("data %q markers %+v", tr.data.String(), tr.markers)
	}
	// Nor does a newline end up inside one.
	tr = parseAll(t, prefix+"junk\r\nnext line")
	if tr.data.String() != "\r\nnext line" || tr.markers != nil {
		t.Fatalf("data %q markers %+v", tr.data.String(), tr.markers)
	}
	// One that grows too long is dropped, and what follows is output again.
	tr = parseAll(t, prefix+testNonce+";R;1;", strings.Repeat("x", maxMarkerBytes), "after")
	if tr.data.String() != "after" || tr.markers != nil {
		t.Fatalf("data %.20q… markers %+v", tr.data.String(), tr.markers)
	}
}
