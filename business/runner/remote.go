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
	machines  []core.Machine
	retry     bool
	histories map[string]*taskHistory
}

// Core forwards terminal events but a lost SSH connection alone need not emit one.
func (s *Service) watchMachines(ctx context.Context, refresh func()) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	discovery := time.NewTicker(discoveryTTL)
	defer discovery.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-discovery.C:
			if known := s.machines.Load(); known != nil && len(known.histories) > 0 {
				refresh()
			}
		case <-ticker.C:
			known := s.machines.Load()
			if known != nil && known.retry {
				refresh()
				continue
			}
			machines, err := s.client.Machines(ctx)
			var previous []core.Machine
			if known != nil {
				previous = known.machines
			}
			if err == nil && !slices.Equal(previous, machines) {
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
	machine  core.Machine
	records  []core.Terminal
	rows     []Row
	partial  bool
	projects []RegisteredProject
	history  *taskHistory
}

type MachineStatus struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Live    int    `json:"live"`
	Pending int    `json:"pending"`
	Partial bool   `json:"partial"`
}

func (m MachineStatus) Available() bool {
	return m.State == "connected" && !m.Partial
}

type RemoteRefresh func(context.Context) ([]Row, []MachineStatus, error)

type Inventory struct {
	Rows     []Row
	Machines []MachineStatus
	Remotes  RemoteRefresh
}

func (s *Service) Overview(ctx context.Context) ([]Row, []MachineStatus, error) {
	inventory, err := s.Inventory(ctx)
	if err != nil || inventory.Remotes == nil {
		return inventory.Rows, inventory.Machines, err
	}
	remote, machines, err := inventory.Remotes(ctx)
	return append(inventory.Rows, remote...), machines, err
}

// Inventory separates fast local updates from remote document reads on the same snapshot.
func (s *Service) Inventory(ctx context.Context) (Inventory, error) {
	list, err := s.client.Inventory(ctx, map[string]string{managedLabel: "1"})
	if err != nil {
		return Inventory{}, fmt.Errorf("list HCR terminals on %s: %w; check hc server start", s.client.Socket, err)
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
	inventory := Inventory{Rows: rows}
	if err != nil || len(remotes) == 0 {
		return inventory, err
	}
	inventory.Machines = make([]MachineStatus, len(remotes))
	for i, remote := range remotes {
		inventory.Machines[i] = MachineStatus{ID: remote.machine.ID, Name: remote.machine.Name, State: remote.machine.State}
	}
	hosts := list.Machines
	inventory.Remotes = func(ctx context.Context) ([]Row, []MachineStatus, error) {
		return s.resolveRemotes(ctx, remotes, hosts)
	}
	return inventory, nil
}

func (s *Service) resolveRemotes(ctx context.Context, remotes []remoteList, hosts []core.Machine) ([]Row, []MachineStatus, error) {
	remoteCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	state := &machineState{machines: hosts}
	previous := s.machines.Load()
	projects, registryErr := s.registered(remoteCtx)
	if len(projects) > 0 {
		state.histories = make(map[string]*taskHistory)
	}
	var group errgroup.Group
	group.SetLimit(4)
	for i := range remotes {
		remote := &remotes[i]
		machine := remote.machine
		if machine.State != "connected" || machine.ID == "" || machine.Name == "" || strings.Contains(machine.ID, "/") {
			continue
		}
		remote.partial = registryErr != nil
		for _, project := range projects {
			if project.MachineID == machine.ID {
				remote.projects = append(remote.projects, project)
			}
		}
		if len(remote.records) == 0 && len(remote.projects) == 0 {
			continue
		}
		if len(remote.projects) > 0 && previous != nil {
			remote.history = previous.histories[machine.ID]
		}
		if remote.history == nil {
			history := newHistory()
			remote.history = &history
		}
		if len(remote.projects) > 0 {
			state.histories[machine.ID] = remote.history
		}
		group.Go(func() error {
			return s.resolveMachine(remoteCtx, remote)
		})
	}
	state.retry = group.Wait() != nil || registryErr != nil
	var rows []Row
	machines := make([]MachineStatus, len(remotes))
	for i, remote := range remotes {
		rows = append(rows, remote.rows...)
		status := MachineStatus{ID: remote.machine.ID, Name: remote.machine.Name, State: remote.machine.State, Partial: remote.partial}
		for _, row := range remote.rows {
			if row.Live {
				status.Live++
			} else if row.Pending {
				status.Pending++
			}
		}
		machines[i] = status
	}
	if ctx.Err() == nil {
		s.machines.Store(state)
	}
	return rows, machines, ctx.Err()
}

func (s *Service) resolveMachine(ctx context.Context, remote *remoteList) error {
	view := taskList{client: s.client, on: remote.machine.ID, history: remote.history}
	var discoveryErr error
	if len(remote.projects) > 0 {
		view.registeredRoots = make(map[string]bool, len(remote.projects))
		for _, project := range remote.projects {
			commands, err := s.discoverRegistered(ctx, project)
			if err != nil {
				discoveryErr = err
				continue
			}
			view.registeredRoots[project.Root] = true
			view.commands = append(view.commands, commands...)
		}
	}
	result, err := view.rows(ctx, remote.records)
	remote.partial = remote.partial || err != nil || discoveryErr != nil
	for i := range result {
		result[i].qualify(remote.machine)
	}
	remote.rows = result
	if err != nil {
		return err
	}
	return discoveryErr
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
		if _, seen := s.history.seen[run]; seen || t.State != "live" && !needed[run] && !s.registeredRoots[t.Labels[rootLabel]] {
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
