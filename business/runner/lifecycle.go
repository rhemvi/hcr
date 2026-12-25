package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
	"golang.org/x/sync/errgroup"
)

func (s *Service) Find(ctx context.Context, id string) (Row, error) {
	rows, err := s.List(ctx)
	if err != nil {
		return Row{}, err
	}
	for _, r := range rows {
		if r.ID == id && r.Root == s.Root() {
			return r, nil
		}
	}
	for _, r := range rows {
		if (r.Live || r.Pending) && r.ControlAddress() == id {
			return r, nil
		}
	}
	return Row{}, fmt.Errorf("no HCR task %q in %s or active task with that address", id, s.Root())
}

func (s *Service) Start(ctx context.Context, row Row) error {
	if !row.Local || row.Root != s.Root() {
		return fmt.Errorf("start %q from its project directory", row.ID)
	}
	if row.Live || row.Pending {
		return fmt.Errorf("%s is already active", row.ID)
	}
	_, err := s.launch(ctx, []string{row.ID}, row.ID)
	return err
}

func (s *Service) Stop(ctx context.Context, row Row) error {
	if row.Pending && row.run != "" {
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		return s.cancelRun(ctx, row.run, s.listen(watchCtx, nil, row.run))
	}
	if !row.Live {
		return fmt.Errorf("%s is not running", row.ID)
	}
	return s.kill(ctx, row.Address)
}

func (s *Service) Restart(ctx context.Context, row Row) error {
	if !row.Local || row.Root != s.Root() {
		return fmt.Errorf("restart %q from its project directory", row.ID)
	}
	if row.Live || row.Pending {
		if err := s.Stop(ctx, row); err != nil {
			return err
		}
		row.Live, row.Pending = false, false
	}
	return s.Start(ctx, row)
}

func (s *Service) kill(ctx context.Context, address string) error {
	t, err := s.client.Get(ctx, address)
	if err != nil {
		return err
	}
	if t.Address != address || !owned(t) {
		return fmt.Errorf("refusing to stop unowned terminal %q", address)
	}
	if t.State != "live" {
		return nil
	}
	if err := s.client.Kill(ctx, address); err != nil {
		if rpc, ok := errors.AsType[*core.RPCError](err); !ok || rpc.Kind != "finished" {
			return err
		}
	}
	return nil
}

// Cancel through the document first so the scheduler stops submitting new work before teardown.
func (s *Service) cancelRun(parent context.Context, run string, events *eventStream) error {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	w := events.watch("", run)
	defer w.close()
	for {
		var doc snapshot
		version, err := s.client.DocGet(ctx, run, &doc)
		if err != nil {
			return err
		}
		if doc.Done {
			return nil
		}
		if !doc.Cancel {
			doc.Cancel = true
			if _, err = s.client.DocSet(ctx, run, version, doc); err != nil {
				if rpc, ok := errors.AsType[*core.RPCError](err); ok && rpc.Kind == "conflict" {
					continue
				}
				return err
			}
		}
		if err := w.wait(ctx); err != nil {
			return err
		}
	}
}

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
	var events *eventStream
	if len(plan.coordinators) > 0 {
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		events = s.listen(watchCtx, nil, "hcr-run-*")
	}
	var group errgroup.Group
	group.SetLimit(8)
	for _, t := range plan.coordinators {
		group.Go(func() error {
			if err := s.cancelRun(ctx, t.Name, events); err != nil {
				if stopErr := s.kill(ctx, t.Address); stopErr != nil {
					return errors.Join(err, stopErr)
				}
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	addresses := make(map[string]bool, len(plan.terminals))
	for _, t := range plan.terminals {
		addresses[t.Address] = true
	}
	if len(plan.coordinators) > 0 {
		current, err := s.records(ctx)
		if err != nil {
			return err
		}
		for _, t := range current {
			if t.State == "live" && t.Labels[roleLabel] != coordinator && slices.ContainsFunc(plan.coordinators, func(c core.Terminal) bool {
				return t.Labels[runLabel] == c.Name && t.Labels[rootLabel] == c.Labels[rootLabel]
			}) {
				addresses[t.Address] = true
			}
		}
	}
	var stops errgroup.Group
	stops.SetLimit(8)
	for address := range addresses {
		stops.Go(func() error { return s.kill(ctx, address) })
	}
	return stops.Wait()
}
