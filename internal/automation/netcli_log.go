package automation

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// cliLogBytes bounds what one step of a network device keeps for its
// log file (Options.LogDir). The run record still keeps only its share
// of RunOutputBytes.
const cliLogBytes = 4 << 20

// maxLogNamePart bounds the workflow and the host part of a file name.
const maxLogNamePart = 64

// logStep appends a finished step of a network device to the host's log
// file of this run, which the first step creates: the full output, with
// the same redaction as the run record. Without Options.LogDir nothing
// is written; after an error the host writes no more for this run, and
// the step's outcome is unchanged.
func (h *hostSession) logStep(k int, step Step, res StepResult, raw []byte, over bool, secrets []string) {
	dir := h.rs.s.o.LogDir
	if dir == "" || h.logFailed {
		return
	}
	run := h.rs.a.snapshot()
	if h.log == nil {
		started, err := time.Parse(time.RFC3339Nano, run.CreatedAt)
		if err != nil {
			started = h.rs.s.o.Now()
		}
		f, err := createCLILog(dir, cliLogBase(run.Name, h.f.Name, h.f.Host, started.Local()))
		if err != nil {
			h.logFailed = true
			h.rs.s.o.Logger.Warn("automation: device output log unavailable", "dir", dir, "error", err)
			return
		}
		h.log = f
		h.logWrite(fmt.Sprintf("Workflow: %s\nHost:     %s (%s@%s:%d)\nRun:      %s\nStarted:  %s\n",
			run.Name, h.f.Name, h.f.Username, h.f.Host, h.f.Port, run.ID, started.Local().Format("2006-01-02 15:04:05 -0700")))
	}
	head := "--- Step " + strconv.Itoa(k+1) + ": " + step.Name + " | " + res.Status
	if res.Reason != nil {
		head += " (" + *res.Reason + ")"
	}
	text, _ := redactedStream(raw, res.Status == StatusUnknown || over, secrets)
	switch {
	case text == "":
		text = "(no output)\n"
	case !strings.HasSuffix(text, "\n"):
		text += "\n"
	}
	if over {
		text += "[output truncated]\n"
	}
	h.logWrite("\n" + head + " | " + res.Duration + "s ---\n" + text)
}

// logWrite appends s to the log file; an error closes it for this run.
func (h *hostSession) logWrite(s string) {
	if h.log == nil {
		return
	}
	if _, err := h.log.WriteString(s); err != nil {
		h.rs.s.o.Logger.Warn("automation: device output log not written", "file", filepath.Base(h.log.Name()), "error", err)
		_ = h.log.Close()
		h.log, h.logFailed = nil, true
	}
}

// cliLogBase is <workflow>_<host>_<YYYYMMDD-HHMMSS> without the
// extension, from the host's name or else its address.
func cliLogBase(workflow, name, host string, t time.Time) string {
	if name == "" {
		name = host
	}
	return logNamePart(workflow, "workflow") + "_" + logNamePart(name, "host") + "_" + t.Format("20060102-150405")
}

// logNamePart keeps letters, digits, dot, dash and underscore of s, at
// most maxLogNamePart bytes, and no leading dot, so the file stays
// inside the directory and visible.
func logNamePart(s, fallback string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= maxLogNamePart {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if safe := strings.TrimLeft(b.String(), "."); safe != "" {
		return safe
	}
	return fallback
}

// createCLILog creates base.txt in dir, or base_2.txt and so on when the
// name is taken. An existing file or link is never opened.
func createCLILog(dir, base string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	for i := 1; i <= 100; i++ {
		name := base + ".txt"
		if i > 1 {
			name = fmt.Sprintf("%s_%d.txt", base, i)
		}
		// #nosec G304 -- the name is built by cliLogBase from a restricted alphabet
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, fmt.Errorf("automation: no free log file name for %s", base)
}
