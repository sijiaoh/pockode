package shell

import (
	"strings"
	"unicode/utf8"
)

// Caps from docs/shell.md, "Caps".
const (
	maxLineBytes = 16 * 1024  // text of one line, then "…"
	headCapBytes = 64 * 1024  // the first frozen lines of a block
	tailCapBytes = 192 * 1024 // the last lines, or the last screenRows, whichever is more
	screenRows   = ptyRows    // how far up a cursor can reach
	maxCSIParams = 64         // longer parameters make the sequence ignored
)

// output is the cleaned text a block printed: the escape filter, the line
// model and the caps of docs/shell.md, "Output", fed with what the PTY
// printed between S and F.
//
// Lines are numbered from 0 and the numbers never change. Lines [0, h) are
// the head, [t, n) the tail, [h, t) were cut. Only the last screenRows lines
// are live — a cursor can still reach them — and are kept as cells; a line
// above them is frozen, rendered once, and the caps only ever cut those.
type output struct {
	head      []string // lines [0, len(head)): frozen, kept
	headBytes int
	headOpen  bool     // the next frozen line may still join the head
	tail      []string // frozen lines [t, f)
	tailBytes int
	t         int
	live      []liveLine // lines [f, n)
	f         int

	row, col int // the cursor; row is a line number, at or after f
	pen      style

	// alt: a full-screen program is on the alternate screen, and nothing it
	// draws is kept. fullScreen: that happened at some point in this block.
	alt        bool
	fullScreen bool

	// changed is the lowest line number written since takeChanged, or -1.
	changed int

	state  escState
	params []byte
	// csiBad: the sequence has an intermediate byte or too many parameters,
	// and is read to its end and ignored.
	csiBad bool
	utf    []byte // an incomplete UTF-8 sequence

	// nonce is masked wherever it appears in a line: the integration keeps it
	// in shell variables, which `set` or `typeset` print, and a line is kept
	// in the history and sent to every subscriber.
	nonce string
}

type liveLine struct {
	cells []cell
	// cut: something was written past the last cell a line can hold.
	cut bool
}

type cell struct {
	r  rune
	st style
}

type escState uint8

const (
	escGround escState = iota
	escEsc
	escEscIntermediate
	escCSI
	escString    // OSC, DCS, SOS, PM, APC: dropped up to BEL or ST
	escStringEsc // ESC inside a string: ST, or the start of another sequence
)

// nonceMask is what a nonce in the output is replaced with.
const nonceMask = "<nonce>"

func newOutput(nonce string) *output {
	return &output{live: make([]liveLine, 1), headOpen: true, changed: -1, nonce: nonce}
}

// render is l as it is kept and sent, with the nonce masked.
func (o *output) render(l *liveLine) string {
	if o.nonce == "" {
		return l.render()
	}
	masked := liveLine{cells: maskNonce(l.cells, o.nonce, l.cut), cut: l.cut}
	return masked.render()
}

// maskNonce replaces each nonce in cells with nonceMask. It matches the
// cells' text, not the rendered line, so a style change inside the nonce —
// grep highlighting part of it — does not hide it. On a line cut short
// (cut), a start of the nonce at the end is dropped too: part of a nonce is
// most of one.
func maskNonce(cells []cell, nonce string, cut bool) []cell {
	matchAt := func(cs []cell, at int, want string) bool {
		if len(cs)-at < len(want) {
			return false
		}
		for k := 0; k < len(want); k++ {
			if cs[at+k].r != rune(want[k]) {
				return false
			}
		}
		return true
	}
	var out []cell
	for i := 0; i < len(cells); {
		if !matchAt(cells, i, nonce) {
			if out != nil {
				out = append(out, cells[i])
			}
			i++
			continue
		}
		if out == nil {
			out = append(make([]cell, 0, len(cells)), cells[:i]...)
		}
		for _, r := range nonceMask {
			out = append(out, cell{r: r, st: cells[i].st})
		}
		i += len(nonce)
	}
	if out == nil {
		out = cells
	}
	if !cut {
		return out
	}
	for k := min(len(nonce)-1, len(out)); k > 0; k-- {
		if matchAt(out, len(out)-k, nonce[:k]) {
			return out[:len(out)-k]
		}
	}
	return out
}

// write feeds bytes the program printed.
func (o *output) write(p []byte) {
	for i := 0; i < len(p); i++ {
		b := p[i]
		switch o.state {
		case escGround:
			if len(o.utf) > 0 {
				if b >= 0x80 && b < 0xc0 {
					o.utf = append(o.utf, b)
					if utf8.FullRune(o.utf) {
						o.flushUTF()
					}
					continue
				}
				o.utf = o.utf[:0]
				o.put(utf8.RuneError)
			}
			switch {
			case b == 0x1b:
				o.state = escEsc
			case b < 0x20 || b == 0x7f:
				o.control(b)
			case b < 0x80:
				o.put(rune(b))
			default:
				o.utf = append(o.utf[:0], b)
				if utf8.FullRune(o.utf) {
					o.flushUTF()
				}
			}

		case escEsc:
			switch {
			case b == '[':
				o.state = escCSI
				o.params = o.params[:0]
				o.csiBad = false
			case b == ']' || b == 'P' || b == 'X' || b == '^' || b == '_':
				o.state = escString
			case b >= 0x20 && b <= 0x2f:
				o.state = escEscIntermediate
			case b == 0x1b:
			case b == 0x18 || b == 0x1a:
				o.state = escGround
			case b < 0x20:
			default:
				// A two-byte escape (ESC 7, ESC M, ESC c, …): dropped.
				o.state = escGround
			}

		case escEscIntermediate:
			switch {
			case b >= 0x20 && b <= 0x2f:
			case b == 0x1b:
				o.state = escEsc
			case b == 0x18 || b == 0x1a:
				o.state = escGround
			case b < 0x20:
			default:
				o.state = escGround
			}

		case escCSI:
			switch {
			case b >= 0x30 && b <= 0x3f:
				if len(o.params) < maxCSIParams {
					o.params = append(o.params, b)
				} else {
					o.csiBad = true
				}
			case b >= 0x20 && b <= 0x2f:
				o.csiBad = true
			case b >= 0x40 && b <= 0x7e:
				o.state = escGround
				if !o.csiBad {
					o.csi(b)
				}
			case b == 0x1b:
				o.state = escEsc
			case b == 0x18 || b == 0x1a:
				o.state = escGround
			}

		case escString:
			switch b {
			case 0x07, 0x18, 0x1a:
				o.state = escGround
			case 0x1b:
				o.state = escStringEsc
			}

		case escStringEsc:
			if b == '\\' {
				o.state = escGround
			} else {
				o.state = escEsc
				i--
			}
		}
	}
}

// control acts on a C0 control the line model reads; the others (BEL, SO,
// …) are dropped. On the alternate screen even those are not the block's: a
// full-screen program's cursor is its own, and the model's must be where it
// was when the program leaves.
func (o *output) control(b byte) {
	if o.alt {
		return
	}
	switch b {
	case '\n':
		o.newline()
	case '\r':
		o.col = 0
	case '\b':
		o.col = max(o.col-1, 0)
	case '\t':
		o.col = min((o.col/8+1)*8, maxLineBytes)
	}
}

func (o *output) flushUTF() {
	r, size := utf8.DecodeRune(o.utf)
	o.utf = o.utf[:0]
	if r == utf8.RuneError && size <= 1 {
		o.put(utf8.RuneError)
		return
	}
	if r >= 0x80 && r <= 0x9f {
		return // a C1 control
	}
	o.put(r)
}

// csi acts on a control sequence. Only SGR survives as output; the movements
// the line model reads are applied; the alternate screen is noticed; every
// other sequence is dropped.
func (o *output) csi(final byte) {
	params := string(o.params)
	if params != "" && params[0] >= '<' && params[0] <= '?' {
		if params[0] == '?' && (final == 'h' || final == 'l') {
			for _, p := range strings.Split(params[1:], ";") {
				if p == "1049" || p == "47" || p == "1047" {
					o.alt = final == 'h'
					if o.alt {
						o.fullScreen = true
					}
				}
			}
		}
		return
	}
	if o.alt {
		return
	}
	n := csiNumber(params)
	switch final {
	case 'm':
		o.pen = o.pen.applySGR(params)
	case 'K':
		o.eraseLine(n)
	case 'A':
		o.row = max(o.row-max(n, 1), o.f)
	case 'B':
		o.row = min(o.row+max(n, 1), o.f+len(o.live)-1)
	case 'C':
		o.col = min(o.col+max(n, 1), maxLineBytes)
	case 'D':
		o.col = max(o.col-max(n, 1), 0)
	case 'G':
		o.col = min(max(n, 1)-1, maxLineBytes)
	}
}

// csiNumber reads the first parameter; absent is 0.
func csiNumber(params string) int {
	first, _, _ := strings.Cut(params, ";")
	n, ok := sgrNumber(first)
	if !ok {
		return 0
	}
	return n
}

func (o *output) line() *liveLine { return &o.live[o.row-o.f] }

func (o *output) markChanged(row int) {
	if o.changed < 0 || row < o.changed {
		o.changed = row
	}
}

// put writes r at the cursor, overwriting what is there.
func (o *output) put(r rune) {
	if o.alt {
		return
	}
	l := o.line()
	// A column is a rune, and maxLineBytes runes are at least that many bytes
	// of text: past it a line holds nothing more.
	if o.col >= maxLineBytes {
		if !l.cut {
			l.cut = true
			o.markChanged(o.row)
		}
		return
	}
	for len(l.cells) < o.col {
		l.cells = append(l.cells, cell{r: ' '})
	}
	c := cell{r: r, st: o.pen}
	if o.col < len(l.cells) {
		l.cells[o.col] = c
	} else {
		l.cells = append(l.cells, c)
	}
	o.col++
	o.markChanged(o.row)
}

func (o *output) newline() {
	o.col = 0
	o.row++
	if o.row < o.f+len(o.live) {
		return
	}
	o.live = append(o.live, liveLine{})
	o.markChanged(o.row)
	if len(o.live) > screenRows {
		o.freeze()
	}
}

func (o *output) eraseLine(mode int) {
	l := o.line()
	switch mode {
	case 0:
		if o.col < len(l.cells) {
			l.cells = l.cells[:o.col]
		}
		l.cut = false
	case 1:
		for i := 0; i <= o.col && i < len(l.cells); i++ {
			l.cells[i] = cell{r: ' '}
		}
	case 2:
		l.cells = l.cells[:0]
		l.cut = false
	default:
		return
	}
	o.markChanged(o.row)
}

// freeze renders the top live line, which the cursor can no longer reach,
// into the head or the tail, and applies the caps.
func (o *output) freeze() {
	s := o.render(&o.live[0])
	o.live = o.live[1:]
	o.f++
	if o.headOpen && o.headBytes+len(s) <= headCapBytes {
		o.head = append(o.head, s)
		o.headBytes += len(s)
		o.t = o.f
	} else {
		o.headOpen = false
		o.tail = append(o.tail, s)
		o.tailBytes += len(s)
	}
	liveBytes := 0
	for i := range o.live {
		liveBytes += len(o.live[i].cells)
	}
	for len(o.tail) > 0 && o.tailBytes+liveBytes > tailCapBytes {
		o.tailBytes -= len(o.tail[0])
		o.tail[0] = ""
		o.tail = o.tail[1:]
		o.t++
	}
}

// render is a line as it goes on the wire: text and SGR only, starting in
// the default style and ending in it.
func (l *liveLine) render() string {
	var b strings.Builder
	var cur style
	text := 0
	cut := l.cut
	for _, c := range l.cells {
		size := utf8.RuneLen(c.r)
		if text+size > maxLineBytes {
			cut = true
			break
		}
		if c.st != cur {
			if cur != (style{}) {
				b.WriteString("\x1b[0m")
			}
			b.WriteString(c.st.sequence())
			cur = c.st
		}
		b.WriteRune(c.r)
		text += size
	}
	if cur != (style{}) {
		b.WriteString("\x1b[0m")
	}
	if cut {
		b.WriteString("…")
	}
	return b.String()
}

// takeChanged returns the lowest line written since the last call, or -1.
func (o *output) takeChanged() int {
	c := o.changed
	o.changed = -1
	return c
}

// total is the number of lines, not counting a last line nothing has been
// written on — the one the cursor sits on after the last newline.
func (o *output) total() int {
	n := o.f + len(o.live)
	if last := o.live[len(o.live)-1]; len(last.cells) == 0 && !last.cut {
		n--
	}
	return n
}

func (o *output) lineAt(i int) string {
	if i < o.f {
		return o.tail[i-o.t]
	}
	return o.render(&o.live[i-o.f])
}

// snapshot is the kept lines numbered from `from` on: those in [from, h),
// then those in [max(from, t), n).
func (o *output) snapshot(runID string, from int) RunningOutput {
	from = max(from, 0)
	n := o.total()
	out := RunningOutput{RunID: runID, HeadEnd: len(o.head), TailStart: o.t, Total: n, From: from}
	for i := from; i < len(o.head); i++ {
		out.Lines = append(out.Lines, o.head[i])
	}
	for i := max(from, o.t); i < n; i++ {
		out.Lines = append(out.Lines, o.lineAt(i))
	}
	return out
}

// final is the kept lines of a block that is over, head then tail, and where
// they were cut.
func (o *output) final() ([]string, *Omitted) {
	s := o.snapshot("", 0)
	if s.TailStart == s.HeadEnd {
		return s.Lines, nil
	}
	return s.Lines, &Omitted{After: s.HeadEnd, Lines: s.TailStart - s.HeadEnd}
}

// lastLines is the last k kept lines.
func (o *output) lastLines(k int) []string {
	lines, _ := o.final()
	return lines[max(len(lines)-k, 0):]
}
