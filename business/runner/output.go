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
		step := Step{Announcement: cmd.Announcement}
		switch {
		case cmd.Address == "":
			step.Problem = "Could not start command"
		case !ok || t.Labels[rootLabel] != r.Root || t.Labels[commandLabel] != r.ID || t.Labels[runLabel] != r.run:
			step.Problem = "Terminal output unavailable"
		default:
			step.Address, step.Status, step.Detail = t.Address, status(t), terminalDetail(t)
			included = included || t.Address == r.Address
		}
		steps = append(steps, step)
	}
	if !included && r.Address != "" {
		t := terminals[r.Address]
		steps = append(steps, Step{Address: r.Address, Status: status(t), Detail: terminalDetail(t)})
	}
	if len(steps) != 0 {
		r.output = &taskOutput{steps: steps}
	}
}

func (r Row) HasOutput() bool { return r.output != nil || r.Address != "" }

func (r Row) SameRun(other Row) bool {
	return r.run == other.run && (r.run != "" || r.Address == other.Address)
}

func (r Row) SameOutput(other Row) bool {
	return r.run == other.run && r.Address == other.Address && (r.output == other.output ||
		r.output != nil && other.output != nil && slices.Equal(r.output.steps, other.output.steps))
}

// Reuse only final snapshots. A terminal that just exited needs one last read.
func (s *Service) Read(ctx context.Context, row Row, previous []Step) []Step {
	if row.output == nil {
		return nil
	}
	steps := slices.Clone(row.output.steps)
	for i, step := range steps {
		if ctx.Err() != nil {
			return nil
		}
		if step.Address == "" {
			continue
		}
		if i < len(previous) && previous[i].Address == step.Address && previous[i].Status != "Running" && previous[i].Problem == "" {
			steps[i].Text = previous[i].Text
			continue
		}
		text, err := s.client.Read(ctx, step.Address)
		if err != nil {
			steps[i].Problem = "Cannot read output: " + err.Error()
			continue
		}
		steps[i].Text = strings.TrimRight(text, "\n")
	}
	return steps
}
