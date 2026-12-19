package terminal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bifrost0x/webssh/internal/ssh/client"
)

// maxLogName bounds the host part of a log file name.
const maxLogName = 64

// outputLog writes the output of one session as plain text to a file in
// Config.LogDir (the host's log_output option). A nil *outputLog writes
// nothing. After a write error it stops, so a full disk does not end the
// session.
type outputLog struct {
	mu   sync.Mutex
	f    *os.File
	text plainText
}

// openOutputLog starts the log of a session to target. It returns the
// notice the terminal shows first: the file name, or why nothing is
// logged.
func (m *Manager) openOutputLog(target client.Target) (*outputLog, []byte) {
	if !target.Display.LogOutput {
		return nil, nil
	}
	if m.cfg.LogDir == "" {
		return nil, []byte("[webssh] Output logging is on for this host, but TERMINAL_LOG_DIR is not set: nothing is logged.\r\n")
	}
	name := target.Display.Name
	if name == "" {
		name = target.Hop.Host
	}
	f, err := createLogFile(m.cfg.LogDir, logFileBase(name, m.now().Local()))
	if err != nil {
		m.log.Warn("terminal output log unavailable", "dir", m.cfg.LogDir, "err", err)
		return nil, []byte("[webssh] Terminal output log unavailable: nothing is logged. See the server log.\r\n")
	}
	return &outputLog{f: f}, fmt.Appendf(nil, "[webssh] Logging output to %s\r\n", filepath.Base(f.Name()))
}

// logFileBase is <host>_<YYYYMMDD-HHMMSS> without the extension. The
// host keeps only letters, digits, dot, dash and underscore and does not
// start with a dot, so the name stays inside the directory and visible.
func logFileBase(host string, t time.Time) string {
	var b strings.Builder
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= maxLogName {
			break
		}
	}
	safe := strings.TrimLeft(b.String(), ".")
	if safe == "" {
		safe = "host"
	}
	return safe + "_" + t.Format("20060102-150405")
}

// createLogFile creates base.log in dir, or base_2.log and so on when a
// session of the same host started in the same second. An existing file
// or link is never opened.
func createLogFile(dir, base string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	for i := 1; i <= 100; i++ {
		name := base + ".log"
		if i > 1 {
			name = fmt.Sprintf("%s_%d.log", base, i)
		}
		// #nosec G304 -- the name is built by logFileBase from a restricted alphabet
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, fmt.Errorf("terminal: no free log file name for %s", base)
}

// write logs the lines data completes.
func (l *outputLog) write(data []byte) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return
	}
	if out := l.text.write(data); len(out) > 0 {
		if _, err := l.f.Write(out); err != nil {
			_ = l.f.Close()
			l.f = nil
		}
	}
}

// close writes the unfinished line and closes the file; later writes do
// nothing.
func (l *outputLog) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return
	}
	_, _ = l.f.Write(l.text.flush())
	_ = l.f.Close()
	l.f = nil
}
