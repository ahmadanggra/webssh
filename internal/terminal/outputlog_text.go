package terminal

import (
	"strconv"
	"unicode/utf8"
)

// maxLogLine bounds one line of the plain-text log; a longer line is
// broken there, so output without line ends cannot grow it without bound.
const maxLogLine = 8192

// escState is where plainText stands in an escape sequence.
type escState int

const (
	escNone   escState = iota
	escStart           // after ESC
	escInter           // after ESC and an intermediate byte
	escCSI             // control sequence, up to its final byte
	escString          // OSC, DCS, SOS, PM or APC, up to BEL or ST
	escStrEnd          // ESC inside a string: ST if a backslash follows
)

// plainText turns terminal output into the text a reader of the log
// expects: escape sequences are removed and a small line model applies
// carriage return, backspace, cursor moves along the line and erase in
// line, so overwritten text (line editing, a pager's "--More--") does not
// show. Lines are returned once they end. Not safe for concurrent use.
type plainText struct {
	line  []rune
	col   int
	state escState
	param []rune // the parameter bytes of a control sequence
	tail  []byte // the start of a UTF-8 character split across writes
}

// write consumes b and returns the lines it completed, each ending in \n.
func (p *plainText) write(b []byte) []byte {
	var out []byte
	if len(p.tail) > 0 {
		b = append(p.tail, b...)
		p.tail = nil
	}
	for len(b) > 0 {
		r, n := rune(b[0]), 1
		if b[0] >= utf8.RuneSelf {
			if !utf8.FullRune(b) {
				p.tail = append([]byte(nil), b...)
				break
			}
			r, n = utf8.DecodeRune(b)
		}
		b = b[n:]
		out = p.rune(r, out)
	}
	return out
}

// flush returns the unfinished line, if any, and forgets it.
func (p *plainText) flush() []byte {
	if len(p.line) == 0 {
		return nil
	}
	return p.endLine(nil)
}

func (p *plainText) rune(r rune, out []byte) []byte {
	switch p.state {
	case escStart:
		switch {
		case r == '[':
			p.state, p.param = escCSI, p.param[:0]
		case r == ']' || r == 'P' || r == 'X' || r == '^' || r == '_':
			p.state = escString
		case r >= 0x20 && r <= 0x2f:
			p.state = escInter
		default:
			p.state = escNone
		}
		return out
	case escInter:
		if r < 0x20 || r > 0x2f {
			p.state = escNone
		}
		return out
	case escCSI:
		if r >= 0x40 && r <= 0x7e {
			p.state = escNone
			p.control(r)
		} else if len(p.param) < 32 {
			p.param = append(p.param, r)
		}
		return out
	case escString:
		if r == 0x07 {
			p.state = escNone
		} else if r == 0x1b {
			p.state = escStrEnd
		}
		return out
	case escStrEnd:
		p.state = escString
		if r == '\\' {
			p.state = escNone
		}
		return out
	}
	switch {
	case r == '\n':
		return p.endLine(out)
	case r == '\r':
		p.col = 0
	case r == '\b':
		p.col = max(p.col-1, 0)
	case r == 0x1b:
		p.state = escStart
	case r == '\t' || r >= 0x20 && r != 0x7f && (r < 0x80 || r > 0x9f):
		if p.col >= maxLogLine {
			out = p.endLine(out)
		}
		p.put(r)
	}
	return out
}

// put writes r at the cursor, filling a gap left by a cursor move with
// spaces.
func (p *plainText) put(r rune) {
	for len(p.line) < p.col {
		p.line = append(p.line, ' ')
	}
	if p.col < len(p.line) {
		p.line[p.col] = r
	} else {
		p.line = append(p.line, r)
	}
	p.col++
}

// control applies the control sequences that change the current line;
// the others (colours, modes, other lines) do not change the text.
func (p *plainText) control(final rune) {
	n, err := strconv.Atoi(string(p.param))
	if err != nil {
		n = 0
	}
	steps := max(n, 1)
	switch final {
	case 'K': // erase in line
		switch n {
		case 0:
			p.line = p.line[:min(p.col, len(p.line))]
		case 1:
			for i := 0; i <= p.col && i < len(p.line); i++ {
				p.line[i] = ' '
			}
		case 2:
			p.line = p.line[:0]
		}
	case 'C': // cursor forward
		p.col = min(p.col+steps, maxLogLine)
	case 'D': // cursor back
		p.col = max(p.col-steps, 0)
	case 'G': // cursor to column
		p.col = min(steps-1, maxLogLine)
	}
}

// endLine appends the current line without trailing spaces and starts the
// next one.
func (p *plainText) endLine(out []byte) []byte {
	end := len(p.line)
	for end > 0 && p.line[end-1] == ' ' {
		end--
	}
	for _, r := range p.line[:end] {
		out = utf8.AppendRune(out, r)
	}
	p.line, p.col = p.line[:0], 0
	return append(out, '\n')
}
