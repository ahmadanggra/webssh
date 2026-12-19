package config

import (
	"strings"
	"testing"
)

func TestTerminalLogDir(t *testing.T) {
	c, _ := mustLoad(t, nil)
	if c.Terminal.LogDir != "" {
		t.Errorf("default %q, want empty (logging off)", c.Terminal.LogDir)
	}
	for raw, want := range map[string]string{"/app/terminal_logs": "/app/terminal_logs", " /logs ": "/logs", "": ""} {
		c, _ := mustLoad(t, map[string]string{"TERMINAL_LOG_DIR": raw})
		if c.Terminal.LogDir != want {
			t.Errorf("%q: %q, want %q", raw, c.Terminal.LogDir, want)
		}
	}
}

// A relative directory stops the start: it would depend on the working
// directory of the process.
func TestTerminalLogDirRejectsRelativePath(t *testing.T) {
	env := baseEnv()
	env["TERMINAL_LOG_DIR"] = "terminal_logs"
	_, _, err := Load(lookupMap(env))
	if err == nil || !strings.Contains(err.Error(), "TERMINAL_LOG_DIR") {
		t.Fatalf("relative path: %v, want an error naming TERMINAL_LOG_DIR", err)
	}
}
