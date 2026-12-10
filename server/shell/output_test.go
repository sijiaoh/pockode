package shell

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func render(in ...string) []string {
	o := newOutput("")
	for _, s := range in {
		o.write([]byte(s))
	}
	lines, _ := o.final()
	return lines
}

func TestLineModel(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"lines", "a\r\nb\r\n", []string{"a", "b"}},
		{"bare newline goes to column 0", "ab\ncd", []string{"ab", "cd"}},
		{"carriage return overwrites", "hello\rJ", []string{"Jello"}},
		{"progress rewrites one line", "10%\r20%\r100%\r\n", []string{"100%"}},
		{"backspace", "ab\bc", []string{"ac"}},
		{"backspace stops at column 0", "\b\bx", []string{"x"}},
		{"tab to the next multiple of 8", "a\tb", []string{"a       b"}},
		{"erase to end", "hello\r\x1b[2C\x1b[K", []string{"he"}},
		{"erase to start", "hello\x1b[3D\x1b[1K", []string{"   lo"}},
		{"erase whole line", "hello\x1b[2Kx", []string{"     x"}},
		{"up and overwrite", "one\r\ntwo\r\n\x1b[2Aun\r\n", []string{"une", "two"}},
		{"up is clamped at line 0", "a\x1b[9Ab", []string{"ab"}},
		{"down does not make lines", "a\x1b[5Bb", []string{"ab"}},
		{"column", "abcdef\x1b[3GX", []string{"abXdef"}},
		{"right pads with spaces", "a\x1b[3Cb", []string{"a   b"}},
		{"empty last line is not a line", "x\r\n\r\n", []string{"x", ""}},
		{"nothing", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := render(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEscapeFiltering(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"OSC 52 clipboard (BEL)", "a\x1b]52;c;ZXZpbA==\ab", "ab"},
		{"OSC 8 link (ST)", "\x1b]8;;https://evil\x1b\\click\x1b]8;;\x1b\\", "click"},
		{"OSC 0 title", "\x1b]0;title\x07x", "x"},
		{"DCS", "\x1bPq#0;2;0;0;0\x1b\\x", "x"},
		{"APC and PM and SOS", "\x1b_a\x1b\\\x1b^b\x1b\\\x1bXc\x1b\\x", "x"},
		{"private modes", "\x1b[?25l\x1b[?2004hx\x1b[?25h", "x"},
		{"other CSI", "\x1b[2J\x1b[H\x1b[5;5Hx\x1b[s\x1b[u", "x"},
		{"two-byte escapes and charsets", "\x1b7\x1b8\x1b(Bx\x1bM", "x"},
		{"C0 controls", "a\x07\x00\x0e\x0f\x7fb", "ab"},
		{"C1 controls as UTF-8", "a\u009b31mb\u0085c", "a31mbc"},
		{"raw 8-bit CSI is invalid UTF-8", "a\x9bb", "a�b"},
		{"invalid UTF-8", "a\xffb\xe2\x82c", "a�b�c"},
		{"valid UTF-8", "日本 ✓ é", "日本 ✓ é"},
		{"CAN aborts a sequence", "\x1b[3\x18x", "x"},
		{"intermediate makes CSI ignored", "\x1b[1 qx", "x"},
		{"ESC inside a string starts a new sequence", "\x1b]0;t\x1b[31mx", "\x1b[31mx\x1b[0m"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := strings.Join(render(tt.in), "\n")
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
			// Split anywhere, the result is the same.
			for cut := 0; cut <= len(tt.in); cut++ {
				if got := strings.Join(render(tt.in[:cut], tt.in[cut:]), "\n"); got != tt.want {
					t.Fatalf("cut %d: got %q, want %q", cut, got, tt.want)
				}
			}
		})
	}
}

func TestSGR(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"colour and reset", "\x1b[31mred\x1b[0m plain", []string{"\x1b[31mred\x1b[0m plain"}},
		{"style carries to the next line, which starts afresh",
			"\x1b[1;32mok\r\nstill\x1b[m",
			[]string{"\x1b[1;32mok\x1b[0m", "\x1b[1;32mstill\x1b[0m"}},
		{"bright, 256 and truecolour", "\x1b[91ma\x1b[38;5;208mb\x1b[48;2;1;2;3mc",
			[]string{"\x1b[91ma\x1b[0m\x1b[38;5;208mb\x1b[0m\x1b[38;5;208;48;2;1;2;3mc\x1b[0m"}},
		{"colon forms", "\x1b[38:2::10:20:30ma\x1b[4:3mb\x1b[4:0mc", []string{"\x1b[38;2;10;20;30ma\x1b[0m\x1b[4;38;2;10;20;30mb\x1b[0m\x1b[38;2;10;20;30mc\x1b[0m"}},
		{"attribute resets", "\x1b[1;3;4mA\x1b[22;23;24mB", []string{"\x1b[1;3;4mA\x1b[0mB"}},
		{"default colours", "\x1b[31;42ma\x1b[39;49mb", []string{"\x1b[31;42ma\x1b[0mb"}},
		{"underline colour is dropped with its arguments", "\x1b[58;5;1;1ma", []string{"\x1b[1ma\x1b[0m"}},
		{"unknown codes are ignored", "\x1b[999;1ma", []string{"\x1b[1ma\x1b[0m"}},
		{"overwrite keeps each cell's style", "\x1b[31mxxx\r\x1b[0my", []string{"y\x1b[31mxx\x1b[0m"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := render(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFullScreen(t *testing.T) {
	for _, mode := range []string{"1049", "47", "1047"} {
		o := newOutput("")
		o.write([]byte("before\r\n\x1b[?" + mode + "h"))
		if !o.alt || !o.fullScreen {
			t.Fatalf("?%sh: not on the alternate screen", mode)
		}
		o.write([]byte("\x1b[2J\x1b[Hdrawn\r\n\x1b[31mmore"))
		o.write([]byte("\x1b[?" + mode + "l"))
		if o.alt {
			t.Fatalf("?%sl: still on the alternate screen", mode)
		}
		o.write([]byte("after"))
		lines, _ := o.final()
		if !reflect.DeepEqual(lines, []string{"before", "after"}) {
			t.Fatalf("?%s: got %q", mode, lines)
		}
		if !o.fullScreen {
			t.Fatal("fullScreen must stay set for the block")
		}
	}
}

func TestLineLengthCap(t *testing.T) {
	long := strings.Repeat("x", maxLineBytes+100)
	got := render(long)
	if want := strings.Repeat("x", maxLineBytes) + "…"; got[0] != want {
		t.Fatalf("got %d bytes, want %d", len(got[0]), len(want))
	}
	// Multi-byte text is cut at a rune, by bytes.
	got = render(strings.Repeat("é", maxLineBytes))
	if want := strings.Repeat("é", maxLineBytes/2) + "…"; got[0] != want {
		t.Fatalf("got %d bytes, want %d", len(got[0]), len(want))
	}
	// Exactly the cap is not cut.
	got = render(strings.Repeat("x", maxLineBytes))
	if strings.HasSuffix(got[0], "…") {
		t.Fatal("a line exactly at the cap was marked cut")
	}
}

func numberedLines(n, width int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%0*d\r\n", width, i)
	}
	return b.String()
}

func TestCapsKeepHeadAndTail(t *testing.T) {
	const width = 1023 // 1 KiB a line with its newline counted out
	o := newOutput("")
	o.write([]byte(numberedLines(2000, width)))
	lines, omitted := o.final()
	if omitted == nil {
		t.Fatal("nothing omitted from 2 MB")
	}
	head := lines[:omitted.After]
	tail := lines[omitted.After:]
	headBytes, tailBytes := 0, 0
	for _, l := range head {
		headBytes += len(l)
	}
	for _, l := range tail {
		tailBytes += len(l)
	}
	if headBytes > headCapBytes || headBytes < headCapBytes-width {
		t.Errorf("head is %d bytes", headBytes)
	}
	if tailBytes > tailCapBytes || tailBytes < tailCapBytes-width {
		t.Errorf("tail is %d bytes", tailBytes)
	}
	if head[0] != fmt.Sprintf("%0*d", width, 0) {
		t.Errorf("head starts with %.10q", head[0])
	}
	if last := tail[len(tail)-1]; last != fmt.Sprintf("%0*d", width, 1999) {
		t.Errorf("tail ends with %.10q", last)
	}
	if got := len(head) + omitted.Lines + len(tail); got != 2000 {
		t.Errorf("head + omitted + tail = %d lines, want 2000", got)
	}
	// The numbers say which lines they are.
	if tail[0] != fmt.Sprintf("%0*d", width, omitted.After+omitted.Lines) {
		t.Errorf("first tail line %.10q is not line %d", tail[0], omitted.After+omitted.Lines)
	}
}

func TestCapsKeepTheLastScreenOfLongLines(t *testing.T) {
	// Lines longer than the tail cap allows 50 of: the 50 the cursor can
	// still reach are kept all the same.
	o := newOutput("")
	o.write([]byte(numberedLines(200, 8000)))
	lines, omitted := o.final()
	if omitted == nil {
		t.Fatal("nothing omitted")
	}
	// The 50th is the empty line the last newline left the cursor on.
	tail := lines[omitted.After:]
	if len(tail) < screenRows-1 {
		t.Fatalf("tail has %d lines, want at least %d", len(tail), screenRows-1)
	}
}

func TestOnlyFrozenLinesAreCut(t *testing.T) {
	// A cursor can go back up 49 lines and rewrite one after a lot of output.
	o := newOutput("")
	o.write([]byte(numberedLines(3000, 200)))
	o.write([]byte("\x1b[49Arewritten"))
	s := o.snapshot("r", 0)
	if s.TailStart == s.HeadEnd {
		t.Fatal("nothing omitted")
	}
	if got := s.Lines[len(s.Lines)-49]; !strings.HasPrefix(got, "rewritten") {
		t.Fatalf("line 49 up is %.20q", got)
	}
}

func TestSnapshotFromAndChanged(t *testing.T) {
	o := newOutput("")
	o.write([]byte("a\r\nb\r\nc"))
	if got := o.takeChanged(); got != 0 {
		t.Fatalf("changed = %d, want 0", got)
	}
	o.write([]byte("\x1b[1A\rx"))
	if got := o.takeChanged(); got != 1 {
		t.Fatalf("changed = %d, want 1", got)
	}
	if got := o.takeChanged(); got != -1 {
		t.Fatalf("changed after take = %d, want -1", got)
	}
	s := o.snapshot("r", 1)
	want := RunningOutput{RunID: "r", Total: 3, From: 1, Lines: []string{"x", "c"}}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("got %+v, want %+v", s, want)
	}
}

func TestFullScreenLeavesTheCursorAlone(t *testing.T) {
	got := render("ab\x1b[?1049h\r\x1b[5Cdraw\b\t\x1b[?1049lcd")
	if want := []string{"abcd"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNonceIsMasked(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	o := newOutput(nonce)
	o.write([]byte("__pockode_nonce=" + nonce + "\r\n__pockode_s=$'\\E]6973;" + nonce + ";S\\a'"))
	frozen, live := o.lineAt(0), o.lineAt(1)
	if frozen != "__pockode_nonce="+nonceMask {
		t.Errorf("frozen line = %q", frozen)
	}
	if live != "__pockode_s=$'\\E]6973;"+nonceMask+";S\\a'" {
		t.Errorf("live line = %q", live)
	}
}

// A line cut short in the middle of the nonce does not keep the part before
// the cut.
func TestNonceCutByTheLineCapIsDropped(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	o := newOutput(nonce)
	pad := strings.Repeat("x", maxLineBytes-10)
	o.write([]byte(pad + nonce + "\r\n"))
	if got := o.lineAt(0); got != pad+"…" {
		t.Errorf("line ends %q", got[max(len(got)-40, 0):])
	}
}

// A style change inside the nonce does not hide it from the mask.
func TestNonceSplitByStyleIsMasked(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	o := newOutput(nonce)
	o.write([]byte("v=" + nonce[:10] + "\x1b[31m" + nonce[10:12] + "\x1b[0m" + nonce[12:] + "\r\n"))
	if got := o.lineAt(0); strings.Contains(got, nonce[12:]) || !strings.Contains(got, "<nonce>") {
		t.Errorf("line = %q", got)
	}
}

// A line that ends in "…" of its own, and was not cut, keeps all of it.
func TestUncutLineKeepsANoncePrefix(t *testing.T) {
	const nonce = "3123456789abcdef0123456789abcdef"
	o := newOutput(nonce)
	o.write([]byte("Loading 3…\r\n"))
	if got := o.lineAt(0); got != "Loading 3…" {
		t.Errorf("line = %q", got)
	}
}

// A nonce that the byte cap would cut — multi-byte text before it — is
// masked whole first, so only the mask is cut.
func TestNonceAtTheByteCapIsMaskedFirst(t *testing.T) {
	const nonce = "3f9a456789abcdef0123456789abcdef"
	for pad := maxLineBytes/2 - 20; pad < maxLineBytes/2; pad++ {
		o := newOutput(nonce)
		o.write([]byte(strings.Repeat("é", pad) + "=" + nonce + "\r\n"))
		if got := o.lineAt(0); strings.Contains(got, nonce[:4]) {
			t.Fatalf("pad %d: line ends %q", pad, got[len(got)-40:])
		}
	}
}
