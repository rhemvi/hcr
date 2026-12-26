package runner

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

const (
	managedLabel  = "hcr.managed"
	rootLabel     = "hcr.root"
	projectLabel  = "hcr.project"
	commandLabel  = "hcr.command"
	targetLabel   = "hcr.target"
	historyLabel  = "hcr.history"
	roleLabel     = "hcr.role"
	runLabel      = "hcr.run"
	instanceLabel = "hcr.instance"
	readyLabel    = "hcr.ready"
	coordinator   = "coordinator"
	application   = "task"
	probe         = "probe"
	deferred      = "deferred"
)

type Service struct {
	project project.Project
	client  core.Client
	binary  string

	machines atomic.Pointer[machineState]
	history  taskHistory
}

type taskHistory struct {
	mu       sync.Mutex
	seen     map[string]string
	finished map[key]progress
}

type taskList struct {
	client   core.Client
	root     string
	commands []Row
	history  *taskHistory
	on       string
}

func newHistory() taskHistory {
	return taskHistory{seen: make(map[string]string), finished: make(map[key]progress)}
}

type Row struct {
	Machine, MachineID                             string
	Root, ID, Description, Address, Status, Detail string
	Instance                                       string
	Live, Local, Pending                           bool
	run, coordinator                               string
	output                                         *taskOutput
}

func New(p project.Project, client core.Client, binary string) *Service {
	return &Service{project: p, client: client, binary: binary, history: newHistory()}
}

func (s *Service) Root() string { return s.project.Root }

func (s *Service) Commands() []Row {
	rows := make([]Row, len(s.project.Tasks))
	for i, t := range s.project.Tasks {
		rows[i] = Row{Root: s.Root(), ID: t.Name, Description: t.Description, Local: true, Status: "Not started"}
	}
	return rows
}

func projectID(root string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(root))) }

func terminalName(root, id string) string {
	hash := sha256.Sum256([]byte(root + "\x00" + id))
	return fmt.Sprintf("hcr-%x", hash[:12])
}

func labels(root, id, role, run string) map[string]string {
	return map[string]string{managedLabel: "1", rootLabel: root, projectLabel: projectID(root), commandLabel: id, roleLabel: role, runLabel: run}
}

func auxiliaryName(root, run, role, id string) string {
	return terminalName(root, run+"\x00"+role+"\x00"+id)
}

func owned(t core.Terminal) bool {
	l := t.Labels
	root, id, run := l[rootLabel], l[commandLabel], l[runLabel]
	if t.Address == "" || strings.Contains(t.Address, "/") || l[managedLabel] != "1" || !filepath.IsAbs(root) || filepath.Clean(root) != root || l[projectLabel] != projectID(root) || id == "" {
		return false
	}
	if instance := l[instanceLabel]; instance != "" {
		role := l[roleLabel]
		return (role == application || role == deferred) && strings.HasPrefix(run, "hcr-run-") &&
			t.Name == auxiliaryName(root, run, role, id+"\x00"+instance)
	}
	switch l[roleLabel] {
	case coordinator:
		return strings.HasPrefix(run, "hcr-run-") && t.Name == run && id == run
	case probe, deferred:
		return run != "" && t.Name == auxiliaryName(root, run, l[roleLabel], id)
	case application, "":
		return t.Name == terminalName(root, id)
	}
	return false
}

// Watch invalidates the task list when terminal lifecycle or coordinator progress changes.
func (s *Service) Watch(ctx context.Context, refresh func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.watchMachines(ctx, refresh)
	return s.client.Subscribe(ctx, map[string]string{managedLabel: "1"}, []string{"hcr-run-*"}, func(kind string) {
		switch kind {
		case "snapshot", "created", "finished", "lost", "restarted", "removed", "labels", "doc":
			refresh()
		}
	})
}

func (s *Service) records(ctx context.Context) ([]core.Terminal, error) {
	records, err := s.client.List(ctx, map[string]string{managedLabel: "1"})
	if err != nil {
		return nil, fmt.Errorf("list HCR terminals on %s: %w; check hc server start", s.client.Socket, err)
	}
	return slices.DeleteFunc(records, func(t core.Terminal) bool { return !owned(t) }), nil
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

func status(t core.Terminal) string {
	switch {
	case t.Address == "":
		return "Not started"
	case t.State == "live":
		return "Running"
	case t.Reason == "killed":
		return "Stopped"
	case t.ExitCode != nil && *t.ExitCode == 0:
		return "Completed"
	default:
		return "Failed"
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
	r.Address, r.Live, r.Status, r.Detail = t.Address, t.State == "live", status(t), terminalDetail(t)
	switch {
	case step.State != "" && step.Address == "" && !r.Live:
		r.Address = ""
		r.Status, r.Detail = step.State, step.Detail
		r.Pending = step.State == "Waiting" || step.State == "Starting"
	case step.ignoredFailure(t, false):
		r.Status, r.Detail = step.State, step.Detail
	case !r.Live && (step.State == "Stopped" || step.State == "Failed" && step.Address != t.Address):
		r.Status, r.Detail = step.State, step.Detail
	case t.Address != "" && t.Address == step.Address:
		switch {
		case r.Live && (step.State == "Ready" || step.State == "Starting"):
			r.Status, r.Detail = step.State, step.Detail
		case !r.Live && step.State == "Timed out":
			r.Status, r.Detail = step.State, step.Detail
		case !r.Live && step.State == "Failed" && r.Status != "Stopped":
			r.Status = step.State
			if step.Detail != "Task failed" || r.Detail == "" || t.ExitCode != nil && *t.ExitCode == 0 {
				r.Detail = step.Detail
			}
		case r.Live && (step.State == "Failed" || step.State == "Timed out"):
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
			} else if (root == s.root || t.State == "live") && preferred(t, current) {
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
		return apps[k].State == "live" || step.Address == "" && (step.State == "Waiting" || step.State == "Starting")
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
		if k.root != s.root && !currentActive {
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
		if step.State == "Failed" && term.State != "live" {
			if failure, ok := step.failedCommand(k, byAddress); ok {
				term, step.Address = failure, failure.Address
			}
		}
		row.apply(term, step)
		row.setOutput(step, byAddress)
	}
	rows := s.commands
	for i := range rows {
		id := key{s.root, rows[i].ID}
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
			Live: true, Status: "Running", Address: t.Address, Instance: t.Address,
		}
		row.setOutput(progress{}, byAddress)
		rows = append(rows, row)
	}
	slices.SortFunc(rows[count:], func(a, b Row) int {
		return cmp.Or(strings.Compare(a.Root, b.Root), strings.Compare(a.ID, b.ID), strings.Compare(a.Instance, b.Instance))
	})
	return rows, err
}

// Only a service recheck may report on another run's terminal. Keep its original command log.
func serviceProgress(runs map[string]core.Terminal, current, other progress) progress {
	if newer(runs[other.run], runs[current.run]) {
		current, other = other, current
	}
	if len(current.Steps) == 0 {
		current.Steps, current.Omitted = other.Steps, other.Omitted
	}
	return current
}

// Keep concurrent runs separate until their task states and terminals have been paired.
func (s taskList) progress(ctx context.Context, runs map[string]core.Terminal, apps map[executionKey]core.Terminal, byAddress map[string]core.Terminal) (map[executionKey]progress, error) {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	for run, revision := range s.history.seen {
		if t, ok := runs[run]; !ok || t.Labels[historyLabel] != revision {
			delete(s.history.seen, run)
		}
	}
	needed := make(map[string]bool)
	services := make(map[key]core.Terminal)
	for k, t := range apps {
		needed[k.run] = true
		if t.State == "live" && t.Labels[readyLabel] == "1" {
			services[k.key] = t
		}
	}
	metadata := make(map[executionKey]progress)
	index := func(id key, step progress) {
		k := executionKey{id, step.run}
		if service := byAddress[step.Address]; service.Labels[readyLabel] == "1" && service.Labels[rootLabel] == id.root && service.Labels[commandLabel] == id.id {
			k.run = service.Labels[runLabel]
			if old, ok := metadata[k]; ok && old.Address == step.Address {
				step = serviceProgress(runs, step, old)
			}
		}
		metadata[k] = step
	}
	for id, step := range s.history.finished {
		if _, ok := s.history.seen[step.run]; !ok {
			delete(s.history.finished, id)
		}
	}
	add := func(id key, step progress) {
		service := services[id]
		if service.Address != "" && step.Address == "" && step.run != service.Labels[runLabel] {
			return
		}
		if runs[step.run].State == "live" {
			index(id, step)
			return
		}
		old, ok := s.history.finished[id]
		if service.Address != "" && step.Address != service.Address {
			return
		}
		if ok && old.Address == step.Address && byAddress[step.Address].Labels[readyLabel] == "1" {
			step = serviceProgress(runs, step, old)
		} else if ok && service.Address == "" && !finishedLater(runs[step.run], runs[old.run]) {
			return
		}
		s.history.finished[id] = step
	}
	var remoteDocs map[string]*snapshot
	var readErr error
	if s.on != "" {
		remoteDocs, readErr = s.remoteDocuments(ctx, runs, needed)
	}
	for run, t := range runs {
		root := t.Labels[rootLabel]
		var doc snapshot
		if s.on != "" {
			if remoteDocs[run] == nil {
				continue
			}
			doc = *remoteDocs[run]
		} else {
			if _, seen := s.history.seen[run]; seen || t.State != "live" && root != s.root && !needed[run] {
				continue
			}
			if _, err := s.client.DocGet(ctx, run, &doc); err != nil {
				return nil, err
			}
		}
		target := key{root, t.Labels[targetLabel]}
		if target.id != "" && doc.Tasks[target.id].State == "" && apps[executionKey{target, run}].Address == "" {
			if t.State != "live" {
				add(target, progress{run: run, State: status(t), Detail: terminalDetail(t)})
			} else if !doc.Done {
				add(target, progress{run: run, State: "Waiting"})
			}
		}
		for id, step := range doc.Tasks {
			if step.Joining {
				continue
			}
			k := executionKey{key{root, id}, run}
			step.run = run
			if !doc.Done && step.State == "Running" && apps[k].State != "live" {
				step.State, step.Address = "Waiting", ""
			}
			if !doc.Done && t.State != "live" && (step.State == "Waiting" || step.State == "Starting") {
				step.State, step.Detail = "Failed", "Orchestrator interrupted"
			}
			add(k.key, step)
		}
		if t.State != "live" {
			s.history.seen[run] = t.Labels[historyLabel]
		}
	}
	for id, step := range s.history.finished {
		index(id, step)
	}
	return metadata, readErr
}

func (s *Service) Attach(ctx context.Context, row Row, in *os.File, out io.Writer) error {
	if !row.Live {
		return fmt.Errorf("%s is not running", row.ID)
	}
	return s.client.Attach(ctx, row.route(row.Address), in, out)
}

// LocalTasks lists active tasks on this host or the selected project's tasks with their latest state.
func (s *Service) LocalTasks(ctx context.Context) ([]Row, error) {
	records, err := s.records(ctx)
	if err != nil {
		return nil, err
	}
	if root := s.Root(); root != "" {
		records = slices.DeleteFunc(records, func(t core.Terminal) bool { return t.Labels[rootLabel] != root })
	}
	rows, err := s.localRows(ctx, records)
	if s.Root() == "" {
		rows = slices.DeleteFunc(rows, func(r Row) bool { return !r.Live && !r.Pending })
	}
	return rows, err
}
