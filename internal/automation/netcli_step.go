package automation

import (
	"context"
	"errors"
	"time"
)

// Reasons of a step on a network device.
const (
	// reasonShowOnly: a line of the step is no show command, or the step
	// asks for sudo; nothing was sent.
	reasonShowOnly = "show_only"
	// reasonCLIError: the device refused a command (for example
	// "% Invalid input detected").
	reasonCLIError = "cli_error"
)

// cliStep runs a step on a network device: every line in turn in the
// host's CLI session, which is opened on the first step and kept for the
// next ones. With Options.LogDir the full output also goes to a file.
func (rs *runState) cliStep(h *hostSession, k int, step Step, secrets []string) StepResult {
	started := rs.s.o.Now()
	budget := rs.budget.remaining(h.i)
	var out []byte
	over := false
	result := func(status string, reason *string) StepResult {
		res := shapeResult([2][]byte{out, nil}, [2]bool{over, false}, status, reason, nil, secrets, budget, rs.s.o.Now().Sub(started))
		res.Execution = executionCLI
		h.logStep(k, step, res, out, over, secrets)
		return res
	}
	lines, ok := cliCommands(step)
	if !ok {
		return result(StatusFailed, new(reasonShowOnly))
	}
	if rs.cancelled(true) {
		return result(StatusCancelled, new("cancelled"))
	}
	if h.conn == nil {
		return result(StatusFailed, new("dispatch_failed"))
	}
	ctx, done := rs.watch(rs.a.ctx)
	defer done()
	if h.cli == nil {
		cli, err := openCLI(ctx, h.conn)
		if err != nil {
			if ctx.Err() != nil {
				return result(StatusCancelled, new("cancelled"))
			}
			return result(StatusFailed, new("dispatch_failed"))
		}
		h.cli = cli
	}
	// With a log file the full output is read for it; the record keeps
	// its share (shapeResult).
	capture := streamBytes
	if rs.s.o.LogDir != "" {
		capture = cliLogBytes
	}
	deadline := time.Now().Add(time.Duration(step.Timeout) * time.Second)
	refused := false
	for _, line := range lines {
		part, cut, err := h.cli.run(ctx, line, deadline, max(capture-len(out), 0))
		out, over = append(out, part...), over || cut
		refused = refused || cliError.Match(part)
		if err != nil {
			// The session is in an unknown state: close it.
			h.cli.close()
			h.cli = nil
			return result(StatusUnknown, new(cliFailure(ctx, err)))
		}
	}
	if refused {
		return result(StatusFailed, new(reasonCLIError))
	}
	return result(StatusSucceeded, nil)
}

// cliFailure is the reason of a command that did not return to the
// prompt.
func cliFailure(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return "cancelled"
	case errors.Is(err, errCLITimeout):
		return "timeout"
	}
	return "channel_lost"
}
