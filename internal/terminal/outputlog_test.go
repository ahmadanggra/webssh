package terminal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bifrost0x/webssh/internal/realtime/protocol"
	"github.com/bifrost0x/webssh/internal/ssh/client"
)

func plain(chunks ...string) string {
	var p plainText
	var out []byte
	for _, c := range chunks {
		out = append(out, p.write([]byte(c))...)
	}
	return string(append(out, p.flush()...))
}

func TestPlainText(t *testing.T) {
	for _, c := range []struct {
		name   string
		chunks []string
		want   string
	}{
		{"lines", []string{"show version\r\nCisco IOS XE\r\n"}, "show version\nCisco IOS XE\n"},
		{"unfinished line on flush", []string{"Router#"}, "Router#\n"},
		{"colours", []string{"\x1b[1;32mok\x1b[0m done\r\n"}, "ok done\n"},
		{"sequence split across reads", []string{"a\x1b[", "31", "mb\r\n"}, "ab\n"},
		{"title and ST strings", []string{"\x1b]0;title\x07x\x1bP1$r\x1b\\y\r\n"}, "xy\n"},
		{"charset designation", []string{"\x1b(Bz\r\n"}, "z\n"},
		{"backspace edits", []string{"shw\b\bhow\r\n"}, "show\n"},
		{"carriage return overwrites", []string{"50%\r100%\r\n"}, "100%\n"},
		// IOS erases its pager prompt with backspaces and spaces.
		{"more prompt", []string{" --More-- ", "\b\b\b\b\b\b\b\b\b\b          \b\b\b\b\b\b\b\b\b\b", "line 2\r\n"}, "line 2\n"},
		{"erase in line", []string{"abcdef\x1b[3D\x1b[Kxy\r\n"}, "abcxy\n"},
		{"erase whole line", []string{"junk\x1b[2K\rclean\r\n"}, "clean\n"},
		{"cursor forward", []string{"a\x1b[3Cb\r\n"}, "a   b\n"},
		{"utf-8 split across reads", []string{"gr\xc3", "\xbc\xc3\x9fe\r\n"}, "grüße\n"},
		{"controls dropped", []string{"a\x07\x00b\x7fc\r\n"}, "abc\n"},
		{"trailing spaces", []string{"x   \r\n"}, "x\n"},
	} {
		if got := plain(c.chunks...); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A line without an end is broken at maxLogLine.
func TestPlainTextBoundsALine(t *testing.T) {
	got := plain(strings.Repeat("x", maxLogLine+5))
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 2 || len(lines[0]) != maxLogLine || len(lines[1]) != 5 {
		t.Fatalf("lines of %d bytes", len(got))
	}
}

func TestLogFileBase(t *testing.T) {
	at := time.Date(2026, 12, 19, 14, 30, 5, 0, time.Local)
	for host, want := range map[string]string{
		"c8000v":                 "c8000v_20261219-143005",
		"core sw/1":              "core_sw_1_20261219-143005",
		"../../etc/x":            "_.._etc_x_20261219-143005",
		"..":                     "host_20261219-143005",
		"":                       "host_20261219-143005",
		"Wien-Core.lab":          "Wien-Core.lab_20261219-143005",
		"grüße":                  "gr__e_20261219-143005",
		strings.Repeat("a", 100): strings.Repeat("a", maxLogName) + "_20261219-143005",
	} {
		if got := logFileBase(host, at); got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
	}
}

// Sessions of one host in the same second get their own files; an
// existing file, also a link, is never opened.
func TestCreateLogFileNeverReuses(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "r1_x.log")); err != nil {
		t.Fatal(err)
	}
	var names []string
	for range 2 {
		f, err := createLogFile(dir, "r1_x")
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, filepath.Base(f.Name()))
		_ = f.Close()
	}
	if names[0] != "r1_x_2.log" || names[1] != "r1_x_3.log" {
		t.Fatalf("names %v", names)
	}
}

// A host with log_output writes the plain-text output of its session to
// TERMINAL_LOG_DIR; the terminal names the file first.
func TestSessionLogsOutput(t *testing.T) {
	dir := t.TempDir()
	shells := &fakeShells{}
	m := newManager(t, Config{LogDir: dir}, shells)
	m.profiles = fakeProfiles{"r1": {Owner: 1, Hop: client.Hop{Host: "10.0.0.1", Port: 22, User: "admin", Auth: client.Auth{Password: "pw"}},
		Display: client.Display{ProfileID: "r1", Name: "core router", LogOutput: true}}}
	peer := user(t, 1)
	req := protocol.TerminalOpen{Ch: 1, RequestID: "a", Rows: 24, Cols: 80,
		Target: protocol.OpenTarget{ProfileID: "r1", AuthType: "password"}}
	var res protocol.TerminalOpened
	if werr := call(t, m, peer, protocol.TypeTerminalOpen, req, &res); werr != nil {
		t.Fatalf("open: %+v", werr)
	}
	shells.last(t).push(t, "\x1b[1mRouter#\x1b[0m show clock\r\n*14:30:05 UTC\r\nRouter#")
	eventually(t, "output", func() bool { return strings.Contains(output(t, peer, 1), "*14:30:05") })
	if !strings.Contains(output(t, peer, 1), "[webssh] Logging output to core_router_") {
		t.Errorf("no notice in %q", output(t, peer, 1))
	}
	if werr := call(t, m, peer, protocol.TypeTerminalClose, protocol.SessionRef{SessionID: res.SessionID}, nil); werr != nil {
		t.Fatalf("close: %+v", werr)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "core_router_*.log"))
	if len(files) != 1 {
		t.Fatalf("log files %v", files)
	}
	var got []byte
	eventually(t, "closed log", func() bool {
		got, _ = os.ReadFile(files[0])
		return strings.HasSuffix(string(got), "Router#\n")
	})
	if !strings.Contains(string(got), "Router# show clock\n*14:30:05 UTC\nRouter#\n") {
		t.Fatalf("log %q", got)
	}
	if fi, _ := os.Stat(files[0]); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
}

// Without TERMINAL_LOG_DIR the session opens and says that nothing is
// logged; hosts without the option write nothing and show no notice.
func TestSessionLogNotices(t *testing.T) {
	shells := &fakeShells{}
	m := newManager(t, Config{}, shells)
	m.profiles = fakeProfiles{
		"on":  {Owner: 1, Hop: client.Hop{Host: "a", Port: 22, User: "u", Auth: client.Auth{Password: "pw"}}, Display: client.Display{LogOutput: true}},
		"off": {Owner: 1, Hop: client.Hop{Host: "b", Port: 22, User: "u", Auth: client.Auth{Password: "pw"}}},
	}
	peer := user(t, 1)
	for i, id := range []string{"on", "off"} {
		ch := uint32(i + 1)
		req := protocol.TerminalOpen{Ch: ch, RequestID: id, Rows: 24, Cols: 80,
			Target: protocol.OpenTarget{ProfileID: id, AuthType: "password"}}
		if werr := call(t, m, peer, protocol.TypeTerminalOpen, req, nil); werr != nil {
			t.Fatalf("open %s: %+v", id, werr)
		}
		shells.last(t).push(t, "$ ")
	}
	eventually(t, "output", func() bool { return strings.Contains(output(t, peer, 2), "$ ") })
	if !strings.Contains(output(t, peer, 1), "TERMINAL_LOG_DIR is not set") {
		t.Errorf("channel 1: %q", output(t, peer, 1))
	}
	if strings.Contains(output(t, peer, 2), "[webssh]") {
		t.Errorf("channel 2: %q", output(t, peer, 2))
	}
}
