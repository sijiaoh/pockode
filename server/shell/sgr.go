package shell

import (
	"strconv"
	"strings"
)

// style is the SGR state a cell was written in. It is parsed rather than kept
// as the sequences that set it, so what goes out is rebuilt from known codes
// only and cannot grow however many sequences a program sends.
type style struct {
	attrs uint16
	fg    color
	bg    color
}

// Attribute bits, by the SGR code that sets each.
const (
	attrBold uint16 = 1 << iota
	attrDim
	attrItalic
	attrUnderline
	attrBlink
	attrInverse
	attrHidden
	attrStrike
	attrOverline
)

var attrCodes = [...]struct {
	bit  uint16
	code string
}{
	{attrBold, "1"}, {attrDim, "2"}, {attrItalic, "3"}, {attrUnderline, "4"},
	{attrBlink, "5"}, {attrInverse, "7"}, {attrHidden, "8"}, {attrStrike, "9"},
	{attrOverline, "53"},
}

// color is 0 for the default, otherwise a kind in the top byte and its value
// below.
type color uint32

const (
	colorBasic   color = 1 << 24 // 0–15: 30–37 / 90–97 (40–47 / 100–107)
	colorIndexed color = 2 << 24 // 0–255: 38;5;n
	colorRGB     color = 3 << 24 // 38;2;r;g;b
	colorKind    color = 0xff << 24
)

func (c color) sgr(base int) string {
	v := int(c &^ colorKind)
	switch c & colorKind {
	case colorBasic:
		if v < 8 {
			return strconv.Itoa(base + v)
		}
		return strconv.Itoa(base + 60 + v - 8)
	case colorIndexed:
		return strconv.Itoa(base+8) + ";5;" + strconv.Itoa(v)
	case colorRGB:
		return strconv.Itoa(base+8) + ";2;" + strconv.Itoa(v>>16) + ";" + strconv.Itoa(v>>8&0xff) + ";" + strconv.Itoa(v&0xff)
	}
	return ""
}

// sequence is the SGR that sets s from the default style; "" for the default.
func (s style) sequence() string {
	if s == (style{}) {
		return ""
	}
	var codes []string
	for _, a := range attrCodes {
		if s.attrs&a.bit != 0 {
			codes = append(codes, a.code)
		}
	}
	if s.fg != 0 {
		codes = append(codes, s.fg.sgr(30))
	}
	if s.bg != 0 {
		codes = append(codes, s.bg.sgr(40))
	}
	return "\x1b[" + strings.Join(codes, ";") + "m"
}

// applySGR applies the parameters of one `CSI … m` to s. Codes it does not
// know are ignored.
func (s style) applySGR(params string) style {
	if params == "" {
		return style{}
	}
	fields := strings.Split(params, ";")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		// A colon form (38:2::r:g:b, 4:3) is one field with sub-parameters.
		sub := strings.Split(f, ":")
		code, ok := sgrNumber(sub[0])
		if !ok {
			continue
		}
		switch {
		case code == 0:
			s = style{}
		case code == 1:
			s.attrs |= attrBold
		case code == 2:
			s.attrs |= attrDim
		case code == 3:
			s.attrs |= attrItalic
		case code == 4:
			if len(sub) > 1 && sub[1] == "0" {
				s.attrs &^= attrUnderline
			} else {
				s.attrs |= attrUnderline
			}
		case code == 5 || code == 6:
			s.attrs |= attrBlink
		case code == 7:
			s.attrs |= attrInverse
		case code == 8:
			s.attrs |= attrHidden
		case code == 9:
			s.attrs |= attrStrike
		case code == 21:
			s.attrs |= attrUnderline
		case code == 22:
			s.attrs &^= attrBold | attrDim
		case code == 23:
			s.attrs &^= attrItalic
		case code == 24:
			s.attrs &^= attrUnderline
		case code == 25:
			s.attrs &^= attrBlink
		case code == 27:
			s.attrs &^= attrInverse
		case code == 28:
			s.attrs &^= attrHidden
		case code == 29:
			s.attrs &^= attrStrike
		case code == 53:
			s.attrs |= attrOverline
		case code == 55:
			s.attrs &^= attrOverline
		case code >= 30 && code <= 37:
			s.fg = colorBasic | color(code-30)
		case code >= 90 && code <= 97:
			s.fg = colorBasic | color(code-90+8)
		case code == 39:
			s.fg = 0
		case code >= 40 && code <= 47:
			s.bg = colorBasic | color(code-40)
		case code >= 100 && code <= 107:
			s.bg = colorBasic | color(code-100+8)
		case code == 49:
			s.bg = 0
		case code == 38 || code == 48 || code == 58:
			var c color
			var used int
			if len(sub) > 1 {
				c, ok = extendedColor(sub[1:], true)
			} else {
				c, used, ok = extendedColorFields(fields[i+1:])
				i += used
			}
			if !ok {
				continue
			}
			switch code {
			case 38:
				s.fg = c
			case 48:
				s.bg = c
			}
			// 58 (underline colour) is read so its arguments are not taken
			// for codes, and dropped.
		}
	}
	return s
}

// extendedColorFields reads 5;n or 2;r;g;b from the fields after a 38 or 48,
// and says how many it used.
func extendedColorFields(fields []string) (color, int, bool) {
	if len(fields) == 0 {
		return 0, 0, false
	}
	switch fields[0] {
	case "5":
		if len(fields) < 2 {
			return 0, len(fields), false
		}
		c, ok := extendedColor(fields[:2], false)
		return c, 2, ok
	case "2":
		if len(fields) < 4 {
			return 0, len(fields), false
		}
		c, ok := extendedColor(fields[:4], false)
		return c, 4, ok
	}
	return 0, 0, false
}

// extendedColor reads [5 n] or [2 r g b]; the colon form may also carry a
// colour-space id before r: [2 cs r g b].
func extendedColor(args []string, colon bool) (color, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "5":
		if len(args) < 2 {
			return 0, false
		}
		n, ok := sgrNumber(args[1])
		if !ok || n > 255 {
			return 0, false
		}
		return colorIndexed | color(n), true
	case "2":
		rgb := args[1:]
		if colon && len(rgb) >= 4 {
			rgb = rgb[1:]
		}
		if len(rgb) < 3 {
			return 0, false
		}
		var v color
		for _, f := range rgb[:3] {
			n, ok := sgrNumber(f)
			if !ok || n > 255 {
				return 0, false
			}
			v = v<<8 | color(n)
		}
		return colorRGB | v, true
	}
	return 0, false
}

// sgrNumber reads one parameter; empty is 0, as in every CSI.
func sgrNumber(s string) (int, bool) {
	if s == "" {
		return 0, true
	}
	if len(s) > 5 {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, true
}
