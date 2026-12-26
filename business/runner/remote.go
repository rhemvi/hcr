package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
	"golang.org/x/sync/errgroup"
)

// Use the permanent Core ID for requests even if the display alias is reassigned.
func (r Row) route(address string) string {
	if r.Machine == "" {
		return address
	}
	return r.MachineID + "/" + strings.TrimPrefix(address, r.Machine+"/")
}

func (r *Row) qualify(m core.Machine) {
	qualify := func(address string) string {
		if address == "" {
			return ""
		}
		return m.Name + "/" + address
	}
	r.Machine, r.MachineID = m.Name, m.ID
	r.Address = qualify(r.Address)
	r.Instance = qualify(r.Instance)
	r.coordinator = qualify(r.coordinator)
	if r.output != nil {
		for i, step := range r.output.steps {
			r.output.steps[i].Address = qualify(step.Address)
		}
	}
}

type machineState struct {
	machines []core.Machine
	retry    bool
}

// Core forwards terminal events but a lost SSH connection alone need not emit one.
func (s *Service) watchMachines(ctx context.Context, refresh func()) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			known := s.machines.Load()
			if known == nil {
				continue
			}
			if known.retry {
				refresh()
				continue
			}
			machines, err := s.client.Machines(ctx)
			if err == nil && !slices.Equal(known.machines, machines) {
				refresh()
			}
		}
	}
}

func (s *Service) List(ctx context.Context) ([]Row, error) {
	rows, _, err := s.Overview(ctx)
	return rows, err
}

type remoteList struct {
	machine core.Machine
	records []core.Terminal
	rows    []Row
	partial bool
}

type MachineStatus struct {
	Name, State   string
	Live, Pending int
	Partial       bool
}

func (m MachineStatus) Available() bool {
	return m.State == "connected" && !m.Partial
}

// Group by machine before resolving document-local addresses, runs and service reuse.
func (s *Service) Overview(ctx context.Context) ([]Row, []MachineStatus, error) {
	list, err := s.client.Inventory(ctx, map[string]string{managedLabel: "1"})
	if err != nil {
		return nil, nil, fmt.Errorf("list HCR terminals on %s: %w; check hc server start", s.client.Socket, err)
	}
	if len(list.Machines) == 0 {
		s.machines.Store(nil)
	}
	remotes := make([]remoteList, len(list.Machines))
	byName := make(map[string]*remoteList, len(remotes))
	for i, m := range list.Machines {
		remotes[i].machine = m
		if m.State == "connected" && m.ID != "" && m.Name != "" && !strings.Contains(m.ID, "/") {
			byName[m.Name] = &remotes[i]
		}
	}
	local := list.Terminals[:0]
	for _, record := range list.Terminals {
		if name, address, remote := strings.Cut(record.Address, "/"); remote {
			dest := byName[name]
			record.Address = address
			if dest != nil && owned(record) {
				dest.records = append(dest.records, record)
			}
		} else if owned(record) {
			local = append(local, record)
		}
	}
	rows, err := s.localRows(ctx, local)
	if err != nil || len(remotes) == 0 {
		return rows, nil, err
	}
	remoteCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var group errgroup.Group
	group.SetLimit(4)
	for i := range remotes {
		remote := &remotes[i]
		if len(remote.records) == 0 {
			continue
		}
		group.Go(func() error {
			history := newHistory()
			view := taskList{client: s.client, on: remote.machine.ID, history: &history}
			result, err := view.rows(remoteCtx, remote.records)
			remote.partial = err != nil
			for i := range result {
				result[i].qualify(remote.machine)
			}
			remote.rows = result
			return err
		})
	}
	retry := group.Wait() != nil
	machines := make([]MachineStatus, len(remotes))
	for i, remote := range remotes {
		rows = append(rows, remote.rows...)
		status := MachineStatus{Name: remote.machine.Name, State: remote.machine.State, Partial: remote.partial}
		for _, row := range remote.rows {
			if row.Live {
				status.Live++
			} else if row.Pending {
				status.Pending++
			}
		}
		machines[i] = status
	}
	s.machines.Store(&machineState{machines: list.Machines, retry: retry})
	return rows, machines, ctx.Err()
}

func (s *Service) localRows(ctx context.Context, records []core.Terminal) ([]Row, error) {
	view := taskList{client: s.client, root: s.Root(), commands: s.Commands(), history: &s.history}
	return view.rows(ctx, records)
}

// Bound in-flight reads per machine and retain successful documents if another times out.
func (s taskList) remoteDocuments(ctx context.Context, runs map[string]core.Terminal, needed map[string]bool) (map[string]*snapshot, error) {
	docs := make(map[string]*snapshot)
	var mu sync.Mutex
	var group errgroup.Group
	group.SetLimit(4)
	for run, t := range runs {
		if ctx.Err() != nil {
			break
		}
		if t.State != "live" && !needed[run] {
			continue
		}
		group.Go(func() error {
			var doc snapshot
			if _, err := s.client.DocGetOn(ctx, s.on, run, &doc); err != nil {
				return err
			}
			mu.Lock()
			docs[run] = &doc
			mu.Unlock()
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return docs, err
	}
	return docs, ctx.Err()
}
