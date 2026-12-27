package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/rhemvi/hcr/foundation/core"
)

type Shutdown struct {
	coordinators []core.Terminal
	terminals    []core.Terminal
}

func (s *Service) Plan(ctx context.Context, global bool) (Shutdown, error) {
	var plan Shutdown
	records, err := s.records(ctx)
	if err != nil {
		return plan, err
	}
	for _, t := range records {
		if t.State != "live" || !global && t.Labels[rootLabel] != s.Root() {
			continue
		}
		if t.Labels[roleLabel] == coordinator {
			plan.coordinators = append(plan.coordinators, t)
		} else {
			plan.terminals = append(plan.terminals, t)
		}
	}
	return plan, nil
}

func (plan Shutdown) Empty() bool { return len(plan.terminals)+len(plan.coordinators) == 0 }

func (plan Shutdown) Preview(out io.Writer) {
	for _, t := range plan.terminals {
		if t.Labels[roleLabel] != probe {
			fmt.Fprintf(out, "  %q  %q  (%s)\n", t.Labels[rootLabel], t.Labels[commandLabel], t.Address)
		}
	}
	for _, t := range plan.coordinators {
		fmt.Fprintf(out, "  %q  active orchestration (%s)\n", t.Labels[rootLabel], t.Address)
	}
}

func (s *Service) Down(ctx context.Context) error {
	plan, err := s.Plan(ctx, false)
	if err != nil {
		return err
	}
	return s.Shutdown(ctx, plan)
}

func (s *Service) Shutdown(ctx context.Context, plan Shutdown) error {
	var cancelErr, refreshErr error
	if len(plan.coordinators) > 0 {
		watchCtx, cancel := context.WithCancel(ctx)
		events := s.listen(watchCtx, nil, "hcr-run-*")
		cancelErr = stopAll(plan.coordinators, func(t core.Terminal) error {
			if err := s.cancelRun(ctx, "", t.Name, events); err != nil {
				if stopErr := s.stopPlanned(ctx, t); stopErr != nil {
					return errors.Join(err, stopErr)
				}
			}
			return nil
		})
		cancel()
		current, err := s.records(ctx)
		if err != nil {
			refreshErr = err
		} else {
			plan.includeLateStarts(current)
		}
	}
	stopErr := stopAll(plan.terminals, func(t core.Terminal) error {
		return s.stopPlanned(ctx, t)
	})
	return errors.Join(cancelErr, refreshErr, stopErr)
}

// Include children started during cancellation without replacing any previewed terminal.
func (plan *Shutdown) includeLateStarts(current []core.Terminal) {
	runs := make(map[string]string, len(plan.coordinators))
	for _, t := range plan.coordinators {
		runs[t.Name] = t.Labels[rootLabel]
	}
	planned := make(map[string]bool, len(plan.terminals))
	for _, t := range plan.terminals {
		planned[t.Address] = true
	}
	plan.terminals = slices.Clip(plan.terminals)
	for _, t := range current {
		if t.State == "live" && !planned[t.Address] && t.Labels[roleLabel] != coordinator && runs[t.Labels[runLabel]] == t.Labels[rootLabel] {
			plan.terminals = append(plan.terminals, t)
		}
	}
}

func (s *Service) stopPlanned(ctx context.Context, expected core.Terminal) error {
	t, err := s.client.Get(ctx, expected.Address)
	if err != nil {
		return err
	}
	if t.Address != expected.Address || !owned(t) || t.Name != expected.Name || t.CreatedMS != expected.CreatedMS ||
		t.Labels[runLabel] != expected.Labels[runLabel] || t.Labels[rootLabel] != expected.Labels[rootLabel] {
		return fmt.Errorf("refusing to stop changed or unrelated terminal %q", expected.Address)
	}
	if t.State != "live" {
		return nil
	}
	return s.killLive(ctx, t.Address)
}

// Keep cleanup bounded but report every failure in preview order.
func stopAll(terms []core.Terminal, stop func(core.Terminal) error) error {
	if len(terms) == 0 {
		return nil
	}
	failures := make([]error, len(terms))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(8, len(terms)) {
		workers.Go(func() {
			for i := range jobs {
				t := terms[i]
				if err := stop(t); err != nil {
					failures[i] = fmt.Errorf("stop %s (%s): %w", t.Name, t.Address, err)
				}
			}
		})
	}
	for i := range terms {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	return errors.Join(failures...)
}
