package commands

import (
	"strings"

	"github.com/bifrost0x/webssh/internal/pystr"
)

// Joins of the steps of a set: " && " for shells (the default, stored
// as no member) or one step per line for the CLIs of network devices,
// which know no "&&".
const (
	joinAnd     = "and"
	joinNewline = "newline"
)

// joinOption reads the join member of a save: absent, null or "and" is
// the default, "newline" puts each step on its own line.
func joinOption(v any) (bool, error) {
	switch v {
	case nil, joinAnd:
		return false, nil
	case joinNewline:
		return true, nil
	}
	return false, invalid(msgJoinValue)
}

// joinLines is the startup text of a set joined by line: each step
// without its trailing blank lines, with sudo when asked, empty steps
// left out. Shell helpers of chainSteps (":" for empty steps, the
// operator before a trailing comment) do not apply: a device CLI takes
// every line as a command.
func joinLines(parts []string, sudo bool) string {
	var lines []string
	for _, p := range parts {
		if sudo {
			p = prefixSudo(p)
		}
		step := strings.Split(p, "\n")
		for len(step) > 0 && pystr.Strip(step[len(step)-1]) == "" {
			step = step[:len(step)-1]
		}
		if len(step) > 0 {
			lines = append(lines, strings.Join(step, "\n"))
		}
	}
	return strings.Join(lines, "\n")
}
