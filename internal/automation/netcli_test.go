package automation

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"encoding/json/jsontext"

	"github.com/bifrost0x/webssh/internal/pyjson"
	"github.com/bifrost0x/webssh/internal/ssh/client"
)

// fakeDevice is the interactive CLI of an IOS-like router: a banner and
// the prompt after login, answers to a few show commands, a pager every
// pageLines lines, and nothing at all for "show hang".
type fakeDevice struct {
	mu        sync.Mutex
	prompt    string
	banner    string
	pageLines int
	enterOnly bool // print the first prompt only after Enter
	keypad    bool // wrap answers in keypad mode switches, as Arista EOS does
	out       *io.PipeWriter
	in        *io.PipeReader
	pending   []string // lines left behind a pager prompt
	typed     []string
	closed    bool
}

func newFakeDevice() *fakeDevice {
	return &fakeDevice{prompt: "r1#", banner: "\r\n*** Lab router ***\r\n\r\n", pageLines: 24}
}

// shell starts the session: it implements client.Shell.
func (d *fakeDevice) shell() client.Shell {
	r, w := io.Pipe()
	d.in, d.out = r, w
	if !d.enterOnly {
		go d.send(d.banner + d.prompt)
	}
	return d
}

func (d *fakeDevice) send(s string) {
	if d.keypad && strings.HasSuffix(s, d.prompt) {
		if i := strings.Index(s, "\r\n"); i >= 0 {
			s = s[:i+2] + "\x1b[?1h\x1b=" + s[i+2:]
		}
		s = strings.TrimSuffix(s, d.prompt) + "\r\x1b[K\x1b[?1l\x1b>" + d.prompt
	}
	_, _ = d.out.Write([]byte(s))
}

func (d *fakeDevice) Read(p []byte) (int, error) { return d.in.Read(p) }

func (d *fakeDevice) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := string(p)
	switch {
	case s == " " && len(d.pending) > 0:
		go d.page("\b\b\b\b\b\b\b\b\b         \b\b\b\b\b\b\b\b\b")
	case s == "\r":
		go d.send("\r\n" + d.prompt)
	default:
		cmd := strings.TrimSuffix(s, "\r")
		d.typed = append(d.typed, cmd)
		go d.answer(cmd)
	}
	return len(p), nil
}

func (d *fakeDevice) answer(cmd string) {
	echo := cmd + "\r\n"
	switch cmd {
	case "show clock", "sh clock":
		d.send(echo + "*10:00:00.000 UTC Sat Dec 19 2026\r\n" + d.prompt)
	case "show bad":
		d.send(echo + "        ^\r\n% Invalid input detected at '^' marker.\r\n\r\n" + d.prompt)
	case "show hang":
		d.send(echo)
	case "show secret":
		d.send(echo + "enable password s3cret-pw\r\n" + d.prompt)
	case "show run":
		var lines []string
		for i := 1; i <= 2000; i++ {
			lines = append(lines, "interface Loopback"+itoa(int64(i))+" description capture line "+itoa(int64(i)))
		}
		d.mu.Lock()
		d.pending = lines
		d.mu.Unlock()
		d.page(echo)
	case "show long":
		var lines []string
		for i := 1; i <= 60; i++ {
			lines = append(lines, "line "+itoa(int64(i)))
		}
		d.mu.Lock()
		d.pending = lines
		d.mu.Unlock()
		d.page(echo)
	default:
		d.send(echo + "% Unknown command\r\n" + d.prompt)
	}
}

// page sends the next page of pending, then a pager prompt or the prompt.
func (d *fakeDevice) page(prefix string) {
	d.mu.Lock()
	n := min(d.pageLines, len(d.pending))
	chunk := d.pending[:n]
	d.pending = d.pending[n:]
	more := len(d.pending) > 0
	d.mu.Unlock()
	s := prefix + strings.Join(chunk, "\r\n") + "\r\n"
	if more {
		s += " --More-- "
	} else {
		s += d.prompt
	}
	d.send(s)
}

func (d *fakeDevice) Resize(int, int) error { return nil }
func (d *fakeDevice) Wait() error           { return nil }
func (d *fakeDevice) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return d.out.Close()
}

// cliConn is a connection to a network device: exec is refused, a shell
// opens the device's CLI.
type cliConn struct {
	dev   *fakeDevice
	execs int
}

func (c *cliConn) Exec(context.Context, string, io.Reader, io.Writer, io.Writer) (int, error) {
	c.execs++
	return -1, errors.New("exec on a network device")
}
func (c *cliConn) Close() error { return nil }
func (c *cliConn) Shell(context.Context, int, int) (client.Shell, error) {
	return c.dev.shell(), nil
}

func members(t *testing.T, raw string) []pyjson.Member {
	t.Helper()
	m, ok := pyjson.Members(jsontext.Value(raw))
	if !ok {
		t.Fatalf("bad object %s", raw)
	}
	return m
}

func TestIsNetworkDevice(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"platform_icon":"cisco"}`:                              true,
		`{"platform_icon":"auto","detected_platform":"cisco"}`:   true,
		`{"detected_platform":"cisco"}`:                          true,
		`{"platform_icon":"ubuntu","detected_platform":"cisco"}`: false,
		`{"platform_icon":"auto","role_override":"network"}`:     true,
		`{"platform_icon":"debian","role_override":"network"}`:   true,
		`{"platform_icon":"auto","detected_platform":"ubuntu"}`:  false,
		`{"name":"plain"}`: false,
		`{"platform_icon":null,"role_override":"server"}`: false,
	} {
		if got := isNetworkDevice(members(t, raw)); got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
}

func TestCLICommandsAreShowOnly(t *testing.T) {
	for _, c := range []struct {
		step Step
		want []string
	}{
		{Step{Command: "show clock"}, []string{"show clock"}},
		{Step{Command: "  sh ip int br \n\n! comment\n# note\nSHOW version"}, []string{"sh ip int br", "SHOW version"}},
		{Step{Command: "sho run"}, []string{"sho run"}},
		{Step{Command: "show clock\nconfigure terminal"}, nil},
		{Step{Command: "s clock"}, nil},
		{Step{Command: "showx"}, nil},
		{Step{Command: "reload"}, nil},
		{Step{Command: "! only a comment"}, nil},
		{Step{Command: "show clock", Sudo: true}, nil},
	} {
		got, ok := cliCommands(c.step)
		if ok != (c.want != nil) || strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%q sudo=%v: %q %v, want %q", c.step.Command, c.step.Sudo, got, ok, c.want)
		}
	}
}

func openTestCLI(t *testing.T, d *fakeDevice) *cliSession {
	t.Helper()
	cli, err := openCLI(t.Context(), &cliConn{dev: d})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(cli.close)
	return cli
}

func TestCLISessionRunsShowCommands(t *testing.T) {
	cli := openTestCLI(t, newFakeDevice())
	if cli.prompt != "r1#" {
		t.Fatalf("prompt %q", cli.prompt)
	}
	soon := time.Now().Add(5 * time.Second)
	out, over, err := cli.run(t.Context(), "show clock", soon, 4096)
	if err != nil || over || string(out) != "r1#show clock\n*10:00:00.000 UTC Sat Dec 19 2026\n" {
		t.Fatalf("show clock: %q %v %v", out, over, err)
	}
	// The pager is answered and its prompt and erasure do not show.
	out, _, err = cli.run(t.Context(), "show long", soon, 4096)
	if err != nil || strings.Contains(string(out), "More") || strings.Contains(string(out), "\b") {
		t.Fatalf("show long: %q %v", out, err)
	}
	for i := 1; i <= 60; i++ {
		if !strings.Contains(string(out), "\nline "+itoa(int64(i))+"\n") {
			t.Fatalf("line %d missing in %q", i, out)
		}
	}
	out, _, err = cli.run(t.Context(), "show bad", soon, 4096)
	if err != nil || !cliError.Match(out) {
		t.Fatalf("show bad: %q %v", out, err)
	}
	if cliError.Match([]byte("r1#show interfaces\n     0 input errors, 0 CRC\n")) {
		t.Fatal("an error counter counts as a refusal")
	}
	// The output keeps at most the limit.
	out, over, err = cli.run(t.Context(), "show long", soon, 40)
	if err != nil || !over || len(out) != 40 {
		t.Fatalf("limit: %d %v %v", len(out), over, err)
	}
	// A command that never returns to the prompt times out.
	_, _, err = cli.run(t.Context(), "show hang", time.Now().Add(300*time.Millisecond), 4096)
	if !errors.Is(err, errCLITimeout) {
		t.Fatalf("hang: %v", err)
	}
}

// A device that is silent after login gets an Enter.
// Arista EOS switches keypad mode around its output (ESC = and ESC >);
// the prompt after them still ends the command.
func TestCLISessionKeypadEscapes(t *testing.T) {
	t.Parallel()
	d := newFakeDevice()
	d.keypad, d.prompt = true, "ceos1#"
	cli := openTestCLI(t, d)
	out, _, err := cli.run(t.Context(), "show clock", time.Now().Add(5*time.Second), 4096)
	if want := "ceos1#show clock\n*10:00:00.000 UTC Sat Dec 19 2026\n"; err != nil || string(out) != want {
		t.Fatalf("show clock: %q %v, want %q", out, err, want)
	}
}

func TestCLISessionPromptAfterEnter(t *testing.T) {
	d := newFakeDevice()
	d.enterOnly, d.prompt = true, "admin@leaf1>"
	cli := openTestCLI(t, d)
	if cli.prompt != "admin@leaf1>" {
		t.Fatalf("prompt %q", cli.prompt)
	}
}

func TestCleanAppliesOverwrites(t *testing.T) {
	for in, want := range map[string]string{
		"a\r\nb\r\n":         "a\nb\n",
		"\x1b[1mbold\x1b[0m": "bold",
		"abc\b\bX":           "aXc",
		"50%\r100%":          "100%",
		"x   \r\n":           "x\n",
		"\x1b[Kline\x07":     "line",
		"\x1b[?1h\x1b=\rArista\r\n\r\x1b[K\x1b[?1l\x1b>ceos1#": "Arista\nceos1#",
		"\x1b(Bplain\x1b)0":      "plain",
		"\x1b]0;ceos1\x07ceos1#": "ceos1#",
		"\x1b]2;title\x1b\\x":    "x",
		"\x1b7saved\x1b8":        "saved",
	} {
		if got := clean([]byte(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A run on a network device: steps in one CLI session, no exec request,
// show commands only, refusals and secrets handled as for other hosts.
func TestRunOnNetworkDevice(t *testing.T) {
	t.Parallel()
	w := newWorld()
	dev := newFakeDevice()
	conn := &cliConn{dev: dev}
	w.set(func(w *world) {
		w.profiles = append(w.profiles, `{"id":"p4","name":"R1","host":"router.test","port":22,"username":"admin","auth_type":"password","platform_icon":"cisco"}`)
		w.trusted["router.test:22"] = true
		w.passwords["p4"], w.bindings["p4"] = "s3cret-pw", "gen-4"
		w.cli = conn
	})
	c := newClient(t, w)
	run := func(body string) map[string]any {
		id := c.saveBook(body)
		code, review := c.preview(id, "p4")
		if code != 200 {
			t.Fatalf("preview %d %v", code, review)
		}
		code, out := c.start(review["intent"].(string), review["confirmation"].(string))
		if code != 202 {
			t.Fatalf("start %d %v", code, out)
		}
		return c.waitRun(out["run"].(map[string]any)["id"].(string))
	}
	step := func(r map[string]any, k int) map[string]any {
		return r["targets"].([]any)[0].(map[string]any)["steps"].([]any)[k].(map[string]any)
	}
	ok := run(`{"name":"Show","steps":[{"name":"clock","command":"show clock"},{"name":"two","command":"sh clock\nshow secret"}]}`)
	if ok["status"] != "succeeded" {
		t.Fatalf("run: %v", ok)
	}
	if s := step(ok, 0); s["stdout"] != "r1#show clock\n*10:00:00.000 UTC Sat Dec 19 2026\n" || s["execution"] != "cli" || s["exit_code"] != nil {
		t.Fatalf("step 1: %v", s)
	}
	if out := step(ok, 1)["stdout"].(string); !strings.Contains(out, "r1#sh clock\n") || !strings.Contains(out, "enable password [redacted]") {
		t.Fatalf("step 2: %q", out)
	}
	bad := run(`{"name":"Bad","steps":[{"name":"a","command":"show bad"},{"name":"b","command":"show clock"}]}`)
	if s := step(bad, 0); bad["status"] != "failed" || s["reason"] != reasonCLIError || step(bad, 1)["status"] != "skipped" {
		t.Fatalf("refused: %v", bad)
	}
	conf := run(`{"name":"Conf","steps":[{"name":"a","command":"configure terminal"}]}`)
	if s := step(conf, 0); s["reason"] != reasonShowOnly {
		t.Fatalf("config: %v", conf)
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	for _, typed := range dev.typed {
		if strings.HasPrefix(typed, "conf") {
			t.Fatal("a refused step reached the device")
		}
	}
	if conn.execs != 0 {
		t.Fatalf("%d exec requests on a network device", conn.execs)
	}
}
