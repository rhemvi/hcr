package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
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

func (row Row) CanStart() bool {
	return !row.Live && !row.Pending && (row.Local || row.Registered)
}

func (s *Service) Start(ctx context.Context, row Row) (Submission, error) {
	if row.Machine != "" || row.Registered {
		return s.startRegistered(ctx, row)
	}
	if row.Live || row.Pending {
		return Submission{}, fmt.Errorf("%s is already active", row.ID)
	}
	if !s.localTask(row) {
		return Submission{}, fmt.Errorf("start %q from its project directory", row.ID)
	}
	return s.Launch(ctx, []string{row.ID})
}

func (s *Service) localTask(row Row) bool {
	return row.Local && !row.Registered && row.Machine == "" && row.MachineID == "" && row.Root == s.Root()
}

func (s *Service) Stop(ctx context.Context, row Row) error {
	if !row.Live && !row.Pending {
		return fmt.Errorf("%s is not running", row.ID)
	}
	control := row.ControlAddress()
	if control == "" || (row.Machine == "") != (row.MachineID == "") ||
		row.Machine == "" && (row.Registered || strings.Contains(control, "/")) {
		return fmt.Errorf("invalid control address for %q", row.ID)
	}
	address := row.route(control)
	t, err := s.client.Get(ctx, address)
	if err != nil {
		return err
	}
	if !row.matchesControl(t) {
		return fmt.Errorf("refusing to stop changed or unrelated terminal %q", control)
	}
	if t.State != "live" {
		return fmt.Errorf("%s is no longer running", row.ID)
	}
	if row.Live {
		return s.killLive(ctx, address)
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	return s.cancelRun(ctx, row.MachineID, row.run, s.listenOn(watchCtx, row.Machine, nil, row.run))
}

func (row Row) matchesControl(t core.Terminal) bool {
	if row.Machine != "" {
		return row.matchesRemote(t)
	}
	return t.Address == row.ControlAddress() && row.matchesTask(t)
}

func (row Row) matchesRemote(t core.Terminal) bool {
	if t.Address != row.ControlAddress() || !strings.HasPrefix(t.Address, row.Machine+"/") {
		return false
	}
	t.Address = strings.TrimPrefix(t.Address, row.Machine+"/")
	return row.matchesTask(t)
}

func (row Row) matchesTask(t core.Terminal) bool {
	if row.CreatedMS != 0 && row.CreatedMS != t.CreatedMS {
		return false
	}
	if !owned(t) || t.Labels[rootLabel] != row.Root || t.Labels[runLabel] != row.run {
		return false
	}
	if row.Pending {
		return !row.Live && t.Labels[roleLabel] == coordinator && t.Name == row.run
	}
	return t.Labels[commandLabel] == row.ID && (t.Labels[roleLabel] == application || t.Labels[roleLabel] == "")
}

func (s *Service) Restart(ctx context.Context, row Row) (Submission, error) {
	if row.Machine != "" {
		if !row.CanRestart() {
			return Submission{}, fmt.Errorf("cannot restart %q on %s", row.ID, row.Machine)
		}
		args := []string{"restart", row.ID}
		if s.project.AssumeYesSet {
			args = append(args, fmt.Sprintf("--yes=%t", s.project.Invocation.AssumeYes))
		}
		return submitRemote(ctx, s.client, row.Machine, row.Root, args, row)
	}
	return s.restart(ctx, row)
}

func (s *Service) restart(ctx context.Context, row Row) (Submission, error) {
	if !s.localTask(row) {
		return Submission{}, fmt.Errorf("restart %q from its project directory", row.ID)
	}
	in := s.project.Invocation
	in.Args = []string{row.ID}
	target, err := s.project.ValidateTargets(ctx, &in)
	if err != nil {
		return Submission{}, fmt.Errorf("cannot restart %q: %w", row.ID, err)
	}
	if target.Name == "" || target.Name != row.ID {
		return Submission{}, fmt.Errorf("cannot restart %q: task changed or could not be verified", row.ID)
	}
	if row.Live || row.Pending {
		if err := s.Stop(ctx, row); err != nil {
			return Submission{}, err
		}
	}
	return s.launch(ctx, in.Args, target)
}

func (s *Service) kill(ctx context.Context, address string) error {
	t, err := s.client.Get(ctx, address)
	if err != nil {
		return err
	}
	if t.Address != address || !owned(t) || t.Labels[rootLabel] != s.Root() {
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
