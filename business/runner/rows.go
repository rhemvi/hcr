package runner

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/rhemvi/hcr/foundation/core"
)

type Status string

const (
	StatusNotStarted Status = "Not started"
	StatusStarting   Status = "Starting"
	StatusRunning    Status = "Running"
	StatusReady      Status = "Ready"
	StatusWaiting    Status = "Waiting"
	StatusCompleted  Status = "Completed"
	StatusFailed     Status = "Failed"
	StatusBlocked    Status = "Blocked"
	StatusStopped    Status = "Stopped"
	StatusTimedOut   Status = "Timed out"
	StatusUpToDate   Status = "Up to date"
)

type taskHistory struct {
	mu       sync.Mutex
	seen     map[string]string
	finished map[key]progress
}

type taskList struct {
	client          core.Client
	root            string
	commands        []Row
	registeredRoots map[string]bool
	history         *taskHistory
	on              string
}

func newHistory() taskHistory {
	return taskHistory{seen: make(map[string]string), finished: make(map[key]progress)}
}

type Row struct {
	Machine, MachineID                     string
	Root, ID, Description, Address, Detail string
	Status                                 Status
	Registered                             bool
	CreatedMS, FinishedMS                  uint64
	Instance                               string
	Live, Local, Pending                   bool
	run, coordinator                       string
	output                                 *taskOutput
}

func newer(a, b core.Terminal) bool {
	return a.CreatedMS > b.CreatedMS || a.CreatedMS == b.CreatedMS && a.Address > b.Address
}

func preferred(a, b core.Terminal) bool {
	if a.State != b.State {
		return b.Address == "" || a.State == "live"
	}
	return newer(a, b)
}

func status(t core.Terminal) Status {
	switch {
	case t.Address == "":
		return StatusNotStarted
	case t.State == "live":
		return StatusRunning
	case t.Reason == "killed":
		return StatusStopped
	case t.ExitCode != nil && *t.ExitCode == 0:
		return StatusCompleted
	default:
		return StatusFailed
	}
}

type key struct{ root, id string }

type executionKey struct {
	key
	run string
}

// A waiting task has no shell to attach to. Its coordinator is the cancellation target.
func (r Row) ControlAddress() string {
	if r.Pending {
		return r.coordinator
	}
	return r.Address
}

func (r *Row) apply(t core.Terminal, step progress) {
	r.CreatedMS, r.FinishedMS = t.CreatedMS, t.FinishedMS
	r.Address, r.Live, r.Status, r.Detail = t.Address, t.State == "live", status(t), terminalDetail(t)
	switch {
	case step.State != "" && step.Address == "" && !r.Live:
		r.Address = ""
		r.Status, r.Detail = step.State, step.Detail
		r.Pending = step.State == StatusWaiting || step.State == StatusStarting
	case step.ignoredFailure(t, false):
		r.Status, r.Detail = step.State, step.Detail
	case !r.Live && (step.State == StatusStopped || step.State == StatusFailed && step.Address != t.Address):
		r.Status, r.Detail = step.State, step.Detail
	case t.Address != "" && t.Address == step.Address:
		switch {
		case r.Live && (step.State == StatusReady || step.State == StatusStarting):
			r.Status, r.Detail = step.State, step.Detail
		case !r.Live && step.State == StatusTimedOut:
			r.Status, r.Detail = step.State, step.Detail
		case !r.Live && step.State == StatusFailed && r.Status != StatusStopped:
			r.Status = step.State
			if step.Detail != "Task failed" || r.Detail == "" || t.ExitCode != nil && *t.ExitCode == 0 {
				r.Detail = step.Detail
			}
		case r.Live && (step.State == StatusFailed || step.State == StatusTimedOut):
			r.Detail = step.Detail
		}
	}
}

func finishedLater(a, b core.Terminal) bool {
	if a.FinishedMS != b.FinishedMS {
		return a.FinishedMS > b.FinishedMS
	}
	return newer(a, b)
}

func (s taskList) rows(ctx context.Context, records []core.Terminal) ([]Row, error) {
	apps := make(map[executionKey]core.Terminal)
	runs := make(map[string]core.Terminal)
	byAddress := make(map[string]core.Terminal)
	var siblings []core.Terminal
	for _, t := range records {
		root := t.Labels[rootLabel]
		switch t.Labels[roleLabel] {
		case coordinator:
			runs[t.Name] = t
		case probe:
			continue
		case deferred:
			byAddress[t.Address] = t
		default:
			byAddress[t.Address] = t
			k := executionKey{key{root, t.Labels[commandLabel]}, t.Labels[runLabel]}
			current := apps[k]
			if t.State == "live" && current.State == "live" {
				if newer(current, t) {
					apps[k], t = t, current
				}
				siblings = append(siblings, t)
			} else if (root == s.root || s.registeredRoots[root] || t.State == "live") && preferred(t, current) {
				apps[k] = t
			}
		}
	}
	metadata, err := s.progress(ctx, runs, apps, byAddress)
	if err != nil && s.on == "" {
		return nil, err
	}
	for k := range metadata {
		if _, ok := apps[k]; !ok {
			apps[k] = core.Terminal{}
		}
	}
	active := func(k executionKey) bool {
		step := metadata[k]
		return apps[k].State == "live" || step.Address == "" && (step.State == StatusWaiting || step.State == StatusStarting)
	}
	result := func(k executionKey) core.Terminal {
		run := runs[cmp.Or(metadata[k].run, k.run)]
		if run.FinishedMS == 0 && apps[k].Address != "" {
			return apps[k]
		}
		return run
	}
	primary := make(map[key]executionKey)
	var parallel []executionKey
	for k, t := range apps {
		currentActive := active(k)
		if k.root != s.root && !s.registeredRoots[k.root] && !currentActive {
			continue
		}
		old, ok := primary[k.key]
		if !ok {
			primary[k.key] = k
			continue
		}
		oldActive := active(old)
		switch {
		case currentActive && oldActive:
			oldLive, live := apps[old].State == "live", t.State == "live"
			if live && !oldLive || live == oldLive && newer(runs[k.run], runs[old.run]) {
				primary[k.key], k = k, old
			}
			parallel = append(parallel, k)
		case currentActive || !oldActive && finishedLater(result(k), result(old)):
			primary[k.key] = k
		}
	}
	fill := func(row *Row, k executionKey) {
		row.run, row.coordinator = k.run, runs[k.run].Address
		term, step := apps[k], metadata[k]
		if step.State == StatusFailed && term.State != "live" {
			if failure, ok := step.failedCommand(k, byAddress); ok {
				term, step.Address = failure, failure.Address
			}
		}
		row.apply(term, step)
		if row.Address == "" {
			owner := runs[k.run]
			row.CreatedMS, row.FinishedMS = owner.CreatedMS, owner.FinishedMS
		}
		row.setOutput(step, byAddress)
	}
	rows := s.commands
	for i := range rows {
		id := key{rows[i].Root, rows[i].ID}
		if k, ok := primary[id]; ok {
			fill(&rows[i], k)
			delete(primary, id)
		}
	}
	count := len(rows)
	rows = slices.Grow(rows, len(primary)+len(parallel)+len(siblings))
	for _, k := range primary {
		if active(k) || runs[k.run].State == "live" {
			row := Row{Root: k.root, ID: k.id}
			fill(&row, k)
			rows = append(rows, row)
		}
	}
	for _, k := range parallel {
		row := Row{Root: k.root, ID: k.id}
		fill(&row, k)
		row.Instance = row.ControlAddress()
		rows = append(rows, row)
	}
	for _, t := range siblings {
		row := Row{
			Root: t.Labels[rootLabel], ID: t.Labels[commandLabel], run: t.Labels[runLabel],
			CreatedMS: t.CreatedMS, Live: true, Status: StatusRunning, Address: t.Address, Instance: t.Address,
		}
		row.setOutput(progress{}, byAddress)
		rows = append(rows, row)
	}
	slices.SortFunc(rows[count:], func(a, b Row) int {
		return cmp.Or(strings.Compare(a.Root, b.Root), strings.Compare(a.ID, b.ID), strings.Compare(a.Instance, b.Instance))
	})
	return rows, err
}
