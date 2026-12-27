package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rhemvi/hcr/foundation/core"
)

type Step struct {
	Announcement, Address, Status, Detail string
	Text, Problem                         string
	Ignored                               bool
}

type taskOutput struct {
	steps []Step
}

func terminalDetail(t core.Terminal) string {
	if t.ExitCode != nil {
		return fmt.Sprintf("Exit code %d", *t.ExitCode)
	}
	if t.Signal != nil {
		return fmt.Sprintf("Signal %d", *t.Signal)
	}
	return ""
}

func (p progress) ignoredFailure(t core.Terminal, ignoreError bool) bool {
	return (ignoreError || p.State == StatusCompleted) && p.run == t.Labels[runLabel] && t.ExitCode != nil && *t.ExitCode != 0 && status(t) == StatusFailed
}

func (p progress) commandResult(t core.Terminal, ignoreError bool) Step {
	return Step{Address: t.Address, Status: string(status(t)), Detail: terminalDetail(t), Ignored: p.ignoredFailure(t, ignoreError)}
}

func matchesExecution(t core.Terminal, root, id, run string) bool {
	return t.Labels[rootLabel] == root && t.Labels[commandLabel] == id && t.Labels[runLabel] == run
}

// A failfast cancellation may leave a newer terminal than the command that actually failed.
func (p progress) failedCommand(k executionKey, terminals map[string]core.Terminal) (core.Terminal, bool) {
	for _, cmd := range p.Steps {
		t := terminals[cmd.Address]
		if !cmd.IgnoreError && t.Labels[roleLabel] == application && matchesExecution(t, k.root, k.id, k.run) && status(t) == "Failed" {
			return t, true
		}
	}
	return core.Terminal{}, false
}

// Document addresses must match owned task terminals from the same list snapshot.
func (r *Row) setOutput(p progress, terminals map[string]core.Terminal) {
	if p.run != r.run && p.Address != r.Address {
		p = progress{}
	}
	var steps []Step
	if p.Omitted {
		steps = append(steps, Step{Problem: "Earlier commands omitted"})
	}
	included := false
	for _, cmd := range p.Steps {
		t, ok := terminals[cmd.Address]
		var step Step
		switch {
		case r.Live && t.State == "live" && t.Address != r.Address:
			continue
		case cmd.Address == "":
			step.Problem = "Could not start command"
		case !ok || !matchesExecution(t, r.Root, r.ID, r.run):
			step.Problem = "Terminal output unavailable"
		default:
			step = p.commandResult(t, cmd.IgnoreError)
			included = included || t.Address == r.Address
		}
		step.Announcement = cmd.Announcement
		steps = append(steps, step)
	}
	if !included && r.Address != "" {
		t := terminals[r.Address]
		steps = append(steps, p.commandResult(t, false))
	}
	if len(steps) != 0 {
		r.output = &taskOutput{steps: steps}
	}
}

func (r Row) HasOutput() bool { return r.output != nil || r.Address != "" }

func (r Row) SameRun(other Row) bool {
	return r.MachineID == other.MachineID && r.run == other.run && (r.run != "" || r.Address == other.Address)
}

func (r Row) SameOutput(other Row) bool {
	return r.MachineID == other.MachineID && r.run == other.run && r.Address == other.Address && (r.output == other.output ||
		r.output != nil && other.output != nil && slices.Equal(r.output.steps, other.output.steps))
}

// Reuse only final snapshots. A terminal that just exited needs one last read.
func (s *Service) Read(ctx context.Context, row Row, previous []Step) []Step {
	steps, _ := s.read(ctx, row, previous, "")
	return steps
}

// ReadHistory leaves the live step to the observer and returns its index, or -1.
func (s *Service) ReadHistory(ctx context.Context, row Row, previous []Step) ([]Step, int) {
	var observe string
	if row.Live {
		observe = row.Address
	}
	return s.read(ctx, row, previous, observe)
}

func (s *Service) read(ctx context.Context, row Row, previous []Step, observe string) ([]Step, int) {
	live := -1
	if row.output == nil {
		return nil, -1
	}
	steps := slices.Clone(row.output.steps)
	for i, step := range steps {
		if ctx.Err() != nil {
			return nil, -1
		}
		if step.Address == "" {
			continue
		}
		if step.Address == observe && step.Status == "Running" {
			live = i
			continue
		}
		if i < len(previous) && previous[i].Address == step.Address && previous[i].Status != "Running" && previous[i].Problem == "" {
			steps[i].Text = previous[i].Text
			continue
		}
		text, err := s.client.Read(ctx, row.route(step.Address))
		if err != nil {
			steps[i].Problem = "Cannot read output: " + err.Error()
			continue
		}
		steps[i].Text = strings.TrimRight(text, "\n")
	}
	return steps, live
}
