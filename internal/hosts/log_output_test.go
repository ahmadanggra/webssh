package hosts

import (
	"strings"
	"testing"

	"github.com/bifrost0x/webssh/internal/fault"
	"github.com/bifrost0x/webssh/internal/realtime/protocol"
	"github.com/bifrost0x/webssh/internal/store"
)

// The per-host output log: saved as a boolean in legacy_extra, kept by a
// save without the field, removed by false, carried to the target.
func TestLogOutputSetting(t *testing.T) {
	s := seeded(t, Legacy{})
	ctx := t.Context()
	save := protocol.HostsProfileSave{Name: v(`"Router"`), Host: v(`"r1.example"`), Username: v(`"u"`),
		AuthType: v(`"password"`), LogOutput: v(`true`)}
	out, err := s.SaveProfile(ctx, oracleUser, save)
	if err != nil || !strings.Contains(string(out), `"log_output":true`) {
		t.Fatalf("saved host without the log option: %s %v", out, err)
	}
	id := strings.Trim(field(t, out, "id"), `"`)
	if tgt, err := s.Resolve(ctx, oracleUser, id); err != nil || !tgt.Display.LogOutput {
		t.Fatalf("resolved %+v, %v", tgt.Display, err)
	}
	var extra string
	if err := s.DB.Read(ctx, func(tx *store.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT legacy_extra FROM hosts_profiles WHERE user_id = ? AND "id" = ?`,
			oracleUser, `"`+id+`"`).Scan(&extra)
	}); err != nil {
		t.Fatal(err)
	}
	if extra != `{"log_output":true}` {
		t.Fatalf("legacy_extra %s, want the option outside the columns", extra)
	}
	plain := protocol.HostsProfileSave{ID: v(`"` + id + `"`), Name: v(`"Router"`), Host: v(`"r1.example"`),
		Username: v(`"u"`), AuthType: v(`"password"`)}
	if _, err := s.SaveProfile(ctx, oracleUser, plain); err != nil {
		t.Fatal(err)
	}
	if tgt, _ := s.Resolve(ctx, oracleUser, id); !tgt.Display.LogOutput {
		t.Fatal("a save without the field dropped the log option")
	}
	plain.LogOutput = v(`false`)
	if _, err := s.SaveProfile(ctx, oracleUser, plain); err != nil {
		t.Fatal(err)
	}
	if tgt, _ := s.Resolve(ctx, oracleUser, id); tgt.Display.LogOutput {
		t.Fatal("false kept the log option")
	}
	for _, bad := range []string{`"true"`, `1`, `null`, `{}`} {
		save.LogOutput = v(bad)
		if _, err := s.SaveProfile(ctx, oracleUser, save); code(err) != fault.ValidationError {
			t.Errorf("log_output %s: %v", bad, err)
		}
	}
	// Hosts without the field (every existing one) do not log.
	if tgt, err := s.Resolve(ctx, oracleUser, "0296e087-7c43-42d2-acb0-6703e8f44957"); err != nil || tgt.Display.LogOutput {
		t.Fatalf("existing host: %+v %v", tgt.Display, err)
	}
}
