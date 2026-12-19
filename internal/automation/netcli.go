package automation

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/bifrost0x/webssh/internal/pyjson"
	"github.com/bifrost0x/webssh/internal/ssh/client"
)

// Network devices (routers, switches) have no POSIX shell: an exec request
// does not reach a command interpreter that reports an exit status, and
// many close the connection after one channel. Their steps run in one
// interactive CLI session instead, as an operator types them, and are
// limited to show commands.

// executionCLI is the execution of a step on a network device.
const executionCLI = "cli"

// Bounds of a CLI session. The PTY is as wide as most devices allow, so
// long lines do not wrap, and tall, so few pages need a pager answer.
const (
	cliRows, cliCols = 512, 511
	cliLoginWait     = 20 * time.Second
	cliQuiet         = 300 * time.Millisecond
	maxCLIPrompt     = 128
)

var (
	errCLIClosed  = errors.New("automation: the CLI session closed")
	errCLITimeout = errors.New("automation: no prompt in time")
	errCLIPrompt  = errors.New("automation: no CLI prompt recognised")
	errCLINoShell = errors.New("automation: the connection offers no interactive session")
)

// isNetworkDevice reports whether a saved host is a network device: its
// platform is Cisco (chosen, or detected while the choice is automatic)
// or its role is Network, which marks devices of any vendor.
func isNetworkDevice(members []pyjson.Member) bool {
	page := pyjson.Object(members)
	str := func(name string) string {
		v, _ := pyjson.Get(page, name)
		s, _ := pyString(v)
		return s
	}
	icon := str("platform_icon")
	return icon == "cisco" || (icon == "" || icon == "auto") && str("detected_platform") == "cisco" ||
		str("role_override") == "network"
}

// cliCommands returns the command lines of a step for a network device:
// the non-blank lines without the comments ("!" or "#" first). ok is false
// unless every line is a show command ("show" or its abbreviation "sh",
// "sho" as the first word) and the step does not ask for sudo.
func cliCommands(step Step) (lines []string, ok bool) {
	if step.Sudo {
		return nil, false
	}
	for line := range strings.SplitSeq(step.Command, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '!' || line[0] == '#' {
			continue
		}
		first, _, _ := strings.Cut(line, " ")
		if first = strings.ToLower(first); len(first) < 2 || !strings.HasPrefix("show", first) {
			return nil, false
		}
		lines = append(lines, line)
	}
	return lines, len(lines) > 0
}

// promptLine matches what a CLI prompt looks like: a short line ending in
// "#" or ">" (Cisco, Arista, Aruba, Juniper "user@host>", Huawei "<name>").
var promptLine = regexp.MustCompile(`^\S[^\r\n]{0,126}[#>]\s?$`)

// pagerPrompt matches the pager prompts of common CLIs: "--More--",
// " -- MORE --, next page: Space...", "---(more)---", "<--- More --->".
var pagerPrompt = regexp.MustCompile(`(?i)(<?-+ ?\(?more\b[^\r\n]*?-*>?|press any key to continue[^\r\n]*)\s*$`)

// cliError matches the lines with which devices refuse a command.
var cliError = regexp.MustCompile(`(?im)^\s*(?:%\s*)?(?:invalid input|incomplete command|ambiguous command|unknown command|syntax error|error:|% ?error)`)

// escape matches the control sequences devices send: CSI (cursor moves,
// erase, modes), OSC strings (window titles) and the short ESC forms,
// among them ESC = and ESC > around the output of Arista EOS (keypad
// mode) and ESC ( B (character sets).
var escape = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[ -/]*[0-~])`)

// shellOpener is a connection that starts an interactive session;
// *client.Conn is one.
type shellOpener interface {
	Shell(ctx context.Context, rows, cols int) (client.Shell, error)
}

// Shell starts an interactive session on the wrapped connection.
func (r *releasing) Shell(ctx context.Context, rows, cols int) (client.Shell, error) {
	if s, ok := r.Conn.(shellOpener); ok {
		return s.Shell(ctx, rows, cols)
	}
	return nil, errCLINoShell
}

// cliSession is the interactive session of one network device during a
// run. A goroutine reads the device; commands run one after another.
type cliSession struct {
	sh     client.Shell
	reads  chan []byte
	buf    []byte
	prompt string
}

// openCLI starts an interactive session on conn and waits for the first
// prompt, which later commands must end with.
func openCLI(ctx context.Context, conn Conn) (*cliSession, error) {
	o, ok := conn.(shellOpener)
	if !ok {
		return nil, errCLINoShell
	}
	sh, err := o.Shell(ctx, cliRows, cliCols)
	if err != nil {
		return nil, err
	}
	c := &cliSession{sh: sh, reads: make(chan []byte, 16)}
	go c.read()
	if err := c.learnPrompt(ctx); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *cliSession) read() {
	defer close(c.reads)
	for {
		b := make([]byte, 4096)
		n, err := c.sh.Read(b)
		if n > 0 {
			c.reads <- b[:n]
		}
		if err != nil {
			return
		}
	}
}

func (c *cliSession) close() {
	if c != nil {
		_ = c.sh.Close()
	}
}

// learnPrompt waits for the login output to settle on a prompt line. A
// device that shows a banner first sends the prompt last.
func (c *cliSession) learnPrompt(ctx context.Context) error {
	deadline := time.Now().Add(cliLoginWait)
	for {
		if err := c.next(ctx, deadline, cliQuiet); err != nil && !errors.Is(err, errCLITimeout) {
			return err
		} else if err != nil {
			if p := lastLine(clean(c.buf)); promptLine.MatchString(p) && len(p) <= maxCLIPrompt {
				c.prompt, c.buf = strings.TrimRight(p, " "), nil
				return nil
			}
			if !time.Now().Before(deadline) {
				return errCLIPrompt
			}
			if len(c.buf) == 0 {
				// Some devices print the prompt only after Enter.
				if _, err := c.sh.Write([]byte("\r")); err != nil {
					return errCLIClosed
				}
			}
		}
	}
}

// next appends the next read to buf. It fails with errCLITimeout when
// nothing arrives within quiet or before deadline.
func (c *cliSession) next(ctx context.Context, deadline time.Time, quiet time.Duration) error {
	wait := time.Until(deadline)
	if quiet > 0 {
		wait = min(wait, quiet)
	}
	if wait <= 0 {
		return errCLITimeout
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case b, ok := <-c.reads:
		if !ok {
			return errCLIClosed
		}
		c.buf = append(c.buf, b...)
		return nil
	case <-t.C:
		return errCLITimeout
	case <-ctx.Done():
		return ctx.Err()
	}
}

// maxCLIPending bounds the unread part of a page: output that reaches it
// without a prompt moves to the kept text up to its last full line.
const maxCLIPending = 64 << 10

// run sends one command and returns its output, from the echoed command
// to the next prompt, answering pager prompts on the way. The output
// starts with the prompt and the command, as on screen, and keeps at
// most limit bytes; over reports that more came.
func (c *cliSession) run(ctx context.Context, command string, deadline time.Time, limit int) (out []byte, over bool, err error) {
	c.buf = nil
	if _, err := c.sh.Write([]byte(command + "\r")); err != nil {
		return nil, false, errCLIClosed
	}
	var kept []byte
	keep := func(s string) {
		if room := limit + 1 - len(kept); room > 0 {
			kept = append(kept, s[:min(len(s), room)]...)
		}
	}
	for {
		if err := c.next(ctx, deadline, 0); err != nil {
			return c.finish(kept, limit, false), len(kept) > limit, err
		}
		if len(c.buf) > maxCLIPending {
			if cut := bytes.LastIndexByte(c.buf, '\n'); cut > 0 {
				keep(clean(c.buf[:cut+1]))
				c.buf = append([]byte(nil), c.buf[cut+1:]...)
			}
		}
		text := clean(c.buf)
		switch last := lastLine(text); {
		case pagerPrompt.MatchString(last):
			// What stood before the pager prompt on its line (a space) goes too.
			keep(strings.TrimRight(pagerPrompt.ReplaceAllString(text, ""), " \t"))
			c.buf = nil
			if _, err := c.sh.Write([]byte(" ")); err != nil {
				return c.finish(kept, limit, false), len(kept) > limit, errCLIClosed
			}
		case strings.TrimRight(last, " ") == c.prompt:
			keep(text)
			c.buf = nil
			return c.finish(kept, limit, true), len(kept) > limit, nil
		}
	}
}

// finish turns the kept text into the step output: the prompt and the
// command first, then the device's answer without the closing prompt.
func (c *cliSession) finish(kept []byte, limit int, done bool) []byte {
	text := string(kept)
	if done {
		text = strings.TrimSuffix(strings.TrimRight(text, " "), c.prompt)
	}
	text = c.prompt + strings.TrimLeft(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if len(text) > limit {
		text = text[:limit]
	}
	return []byte(text)
}

// clean turns device output into text: line ends become "\n", control
// sequences go, a carriage return or backspace overwrites what came
// before it on the line, as the screen shows it.
func clean(b []byte) string {
	b = escape.ReplaceAll(b, nil)
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	var out strings.Builder
	for i, line := range strings.Split(string(b), "\n") {
		if i > 0 {
			out.WriteByte('\n')
		}
		var cur []rune
		col := 0
		for _, r := range line {
			switch {
			case r == '\r':
				col = 0
			case r == '\b':
				col = max(col-1, 0)
			case r < 0x20 && r != '\t':
			default:
				if col < len(cur) {
					cur[col] = r
				} else {
					cur = append(cur, r)
				}
				col++
			}
		}
		out.WriteString(strings.TrimRight(string(cur), " "))
	}
	return out.String()
}

func lastLine(s string) string {
	return s[strings.LastIndexByte(s, '\n')+1:]
}
