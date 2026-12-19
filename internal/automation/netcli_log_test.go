package automation

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestCLILogBaseIsSafe(t *testing.T) {
	at := time.Date(2026, 12, 19, 14, 8, 2, 0, time.UTC)
	for _, c := range []struct{ workflow, name, host, want string }{
		{"PM", "c8000v", "172.20.20.2", "PM_c8000v_20261219-140802"},
		{"PM / daily", "", "10.0.0.1", "PM___daily_10.0.0.1_20261219-140802"},
		{"../etc", "..", "", "_etc_host_20261219-140802"},
		{strings.Repeat("w", 100), "r1", "", strings.Repeat("w", maxLogNamePart) + "_r1_20261219-140802"},
	} {
		if got := cliLogBase(c.workflow, c.name, c.host, at); got != c.want {
			t.Errorf("cliLogBase(%q, %q, %q) = %q, want %q", c.workflow, c.name, c.host, got, c.want)
		}
	}
}

func TestRunOnNetworkDeviceWritesFullLog(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.logDir = filepath.Join(t.TempDir(), "logs")
	w.set(func(w *world) {
		w.profiles = append(w.profiles, `{"id":"p4","name":"R1","host":"router.test","port":22,"username":"admin","auth_type":"password","platform_icon":"cisco"}`)
		w.trusted["router.test:22"] = true
		w.passwords["p4"], w.bindings["p4"] = "s3cret-pw", "gen-4"
		w.cli = &cliConn{dev: newFakeDevice()}
	})
	c := newClient(t, w)
	id := c.saveBook(`{"name":"PM","steps":[{"name":"clock","command":"show clock"},{"name":"config","command":"show run\nshow secret"}]}`)
	code, review := c.preview(id, "p4")
	if code != 200 {
		t.Fatalf("preview %d %v", code, review)
	}
	code, out := c.start(review["intent"].(string), review["confirmation"].(string))
	if code != 202 {
		t.Fatalf("start %d %v", code, out)
	}
	run := c.waitRun(out["run"].(map[string]any)["id"].(string))
	if run["status"] != "succeeded" {
		t.Fatalf("run: %v", run)
	}
	kept := run["targets"].([]any)[0].(map[string]any)["steps"].([]any)[1].(map[string]any)
	if kept["output_truncated"] != true || len(kept["stdout"].(string)) > StepOutputBytes {
		t.Fatalf("the record keeps more than its share: %d bytes, truncated %v", len(kept["stdout"].(string)), kept["output_truncated"])
	}
	files, err := os.ReadDir(w.logDir)
	if err != nil || len(files) != 1 || !regexp.MustCompile(`^PM_R1_\d{8}-\d{6}\.txt$`).MatchString(files[0].Name()) {
		t.Fatalf("log files %v %v", files, err)
	}
	data, err := os.ReadFile(filepath.Join(w.logDir, files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"Workflow: PM\nHost:     R1 (admin@router.test:22)\nRun:      " + run["id"].(string) + "\n",
		"\n--- Step 1: clock | succeeded | ",
		"r1#show clock\n*10:00:00.000 UTC Sat Dec 19 2026\n",
		"\n--- Step 2: config | succeeded | ",
		"r1#show run\ninterface Loopback1 description capture line 1\n",
		"interface Loopback2000 description capture line 2000\nr1#show secret\nenable password [redacted]\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("log lacks %q:\n%.600s", want, text)
		}
	}
	if strings.Contains(text, "s3cret-pw") || strings.Contains(text, "More") || strings.Contains(text, "[output truncated]") {
		t.Fatalf("log leaks the password, a pager prompt or was cut:\n%.600s", text)
	}
}
