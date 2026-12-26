package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
	"golang.org/x/sync/errgroup"
)

func (s *Service) Find(ctx context.Context, id string) (Row, error) {
	var rows []Row
	var err error
	if strings.Contains(id, "/") {
		rows, err = s.List(ctx)
	} else {
		var records []core.Terminal
		records, err = s.records(ctx)
		if err == nil {
			rows, err = s.localRows(ctx, records)
		}
	}
	if err != nil {
		return Row{}, err
	}
	for _, r := range rows {
		if r.Machine == "" && r.ID == id && r.Root == s.Root() {
			if strings.Contains(id, "/") && slices.ContainsFunc(rows, func(row Row) bool { return row.Machine != "" && row.ControlAddress() == id }) {
				return Row{}, fmt.Errorf("%q matches both a local task and a remote terminal", id)
			}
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
	if row.Machine != "" || !row.Local || row.Root != s.Root() {
		return fmt.Errorf("start %q from its project directory", row.ID)
	}
	if row.Live || row.Pending {
		return fmt.Errorf("%s is already active", row.ID)
	}
	_, err := s.launch(ctx, []string{row.ID}, row.ID)
	return err
}

func (s *Service) Stop(ctx context.Context, row Row) error {
	if row.Machine != "" {
		if row.MachineID == "" || row.ControlAddress() == "" || (!row.Live && !row.Pending) {
			return fmt.Errorf("invalid remote task %q", row.ID)
		}
		address := row.route(row.ControlAddress())
		t, err := s.client.Get(ctx, address)
		if err != nil {
			return err
		}
		if !row.matchesRemote(t) {
			return fmt.Errorf("refusing to stop changed or unrelated remote terminal %q", row.ControlAddress())
		}
		if t.State != "live" {
			return nil
		}
		if row.Live {
			return s.killLive(ctx, address)
		}
	}
	if row.Pending && row.run != "" {
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		return s.cancelRun(ctx, row.MachineID, row.run, s.listenOn(watchCtx, row.Machine, nil, row.run))
	}
	if !row.Live {
		return fmt.Errorf("%s is not running", row.ID)
	}
	return s.kill(ctx, row.Address)
}

func (row Row) matchesRemote(t core.Terminal) bool {
	if t.Address != row.ControlAddress() || !strings.HasPrefix(t.Address, row.Machine+"/") {
		return false
	}
	t.Address = strings.TrimPrefix(t.Address, row.Machine+"/")
	if !owned(t) || t.Labels[rootLabel] != row.Root || t.Labels[runLabel] != row.run {
		return false
	}
	if row.Pending {
		return !row.Live && t.Labels[roleLabel] == coordinator && t.Name == row.run
	}
	return t.Labels[commandLabel] == row.ID && (t.Labels[roleLabel] == application || t.Labels[roleLabel] == "")
}

func (s *Service) Restart(ctx context.Context, row Row) error {
	if row.Machine != "" {
		if !row.CanRestart() {
			return fmt.Errorf("cannot restart %q on %s", row.ID, row.Machine)
		}
		_, err := submitRemote(ctx, s.client, row.Machine, row.Root, []string{"restart", row.ID}, row)
		return err
	}
	_, err := s.restart(ctx, row)
	return err
}

func (s *Service) restart(ctx context.Context, row Row) (core.Terminal, error) {
	if row.Machine != "" || !row.Local || row.Root != s.Root() {
		return core.Terminal{}, fmt.Errorf("restart %q from its project directory", row.ID)
	}
	if row.Live || row.Pending {
		if err := s.Stop(ctx, row); err != nil {
			return core.Terminal{}, err
		}
	}
	return s.launch(ctx, []string{row.ID}, row.ID)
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
	return s.killLive(ctx, address)
}

func (s *Service) killLive(ctx context.Context, address string) error {
	if err := s.client.Kill(ctx, address); err != nil {
		if rpc, ok := errors.AsType[*core.RPCError](err); !ok || rpc.Kind != "finished" {
			return err
		}
	}
	return nil
}

// Preserve fields written by other HCR versions when setting the coordinator's cancel flag.
func (s *Service) cancelRun(parent context.Context, on, run string, events *eventStream) error {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	w := events.watch("", run)
	defer w.close()
	for {
		var doc map[string]json.RawMessage
		version, err := s.client.DocGetOn(ctx, on, run, &doc)
		if err != nil {
			return err
		}
		if string(doc["done"]) == "true" {
			return nil
		}
		if string(doc["cancel"]) != "true" {
			if doc == nil {
				doc = make(map[string]json.RawMessage)
			}
			doc["cancel"] = json.RawMessage("true")
			if _, err = s.client.DocSetOn(ctx, on, run, version, doc); err != nil {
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
			if err := s.cancelRun(ctx, "", t.Name, events); err != nil {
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
