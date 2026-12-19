package commands_test

import (
	"encoding/json/jsontext"
	"errors"
	"testing"

	"github.com/bifrost0x/webssh/internal/commands"
	"github.com/bifrost0x/webssh/internal/fault"
	"github.com/bifrost0x/webssh/internal/store"
)

func TestSetJoinedByNewline(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, refs{})
	ctx := t.Context()
	addCommand(t, l, 1, "Version", "show version")
	set, err := saveSet(t, l, 1, `{"name":"PM","join":"newline","steps":[{"type":"inline","command":"show clock\n\n"},`+
		`{"type":"library","command_id":"id-1","parameters_override":"| include uptime"},{"type":"inline","command":"! interfaces\nshow ip interface brief"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if member(t, set, "join") != `"newline"` {
		t.Fatalf("join not stored: %s", set)
	}
	text, err := l.Resolve(ctx, 1, "id-2", nil, false)
	if want := "show clock\nshow version | include uptime\n! interfaces\nshow ip interface brief"; err != nil || text != want {
		t.Fatalf("resolved %q %v, want %q", text, err, want)
	}
	text, err = l.Resolve(ctx, 1, "id-2", nil, true)
	if want := "sudo show clock\nsudo show version | include uptime\nsudo ! interfaces\nsudo show ip interface brief"; err != nil || text != want {
		t.Fatalf("with sudo %q %v, want %q", text, err, want)
	}
	dup, err := l.DuplicateSet(ctx, 1, str("id-2"))
	if err != nil || member(t, dup, "join") != `"newline"` {
		t.Fatalf("duplicate loses the join: %s %v", dup, err)
	}
	// Saved again without the option, the set joins with && and stores
	// no join member.
	set, err = saveSet(t, l, 1, `{"id":"id-2","name":"PM","steps":[{"type":"inline","command":"a"},{"type":"inline","command":"b"}]}`)
	if err != nil || member(t, set, "join") != "<absent>" {
		t.Fatalf("join kept: %s %v", set, err)
	}
	if text, err := l.Resolve(ctx, 1, "id-2", nil, false); err != nil || text != "a && b" {
		t.Fatalf("resolved %q %v", text, err)
	}
	if set, err := saveSet(t, l, 1, `{"name":"Linux","join":"and","steps":[{"type":"inline","command":"a"}]}`); err != nil || member(t, set, "join") != "<absent>" {
		t.Fatalf("explicit and: %s %v", set, err)
	}
}

func TestSetJoinRefusals(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, refs{})
	for body, want := range map[string][2]string{
		`{"name":"a","join":"or","steps":[{"type":"inline","command":"x"}]}`: {"set_join", `Command set join must be "and" or "newline"`},
		`{"name":"a","join":true,"steps":[{"type":"inline","command":"x"}]}`: {"set_join", `Command set join must be "and" or "newline"`},
		`{"name":"a","join":"newline","parameters":[{"name":"host"}],"steps":[{"type":"argv","argv":["ping","{{host}}"]}]}`: {
			"set_join_parameters", "Command sets with parameters join their steps with &&"},
	} {
		_, err := saveSet(t, l, 1, body)
		if _, _, message := fault.Status(err); fault.ReasonOf(err) != want[0] || message != want[1] {
			t.Errorf("%s: %q %q", body, fault.ReasonOf(err), message)
		}
	}
}

func TestImportChecksJoin(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, refs{})
	ctx := t.Context()
	load := func(set string) error {
		return l.DB.Write(ctx, func(tx *store.Tx) error {
			return commands.ImportTx(ctx, tx, 1, nil, []jsontext.Value{jsontext.Value(set)})
		})
	}
	if err := load(`{"id":"s1","name":"PM","join":"newline","steps":[{"type":"inline","command":"a"},{"type":"inline","command":"b"}]}`); err != nil {
		t.Fatal(err)
	}
	if text, err := l.Resolve(ctx, 1, "s1", nil, false); err != nil || text != "a\nb" {
		t.Fatalf("resolved %q %v", text, err)
	}
	for _, bad := range []string{
		`{"id":"s2","name":"x","join":"or","steps":[{"type":"inline","command":"a"}]}`,
		`{"id":"s2","name":"x","join":"newline","parameters":[{"name":"h"}],"steps":[{"type":"argv","argv":["ping","{{h}}"]}]}`,
	} {
		if err := load(bad); !errors.Is(err, commands.ErrInvalidRecord) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
