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

	historyMu sync.Mutex
	seen      map[string]string
	finished  map[key]progress
}

type Row struct {
	Root, ID, Description, Address, Status, Detail string
	Instance                                       string
	Live, Local, Pending                           bool
	run                                            string
	output                                         *taskOutput
}

func New(p project.Project, client core.Client, binary string) *Service {
	return &Service{project: p, client: client, binary: binary, seen: make(map[string]string), finished: make(map[key]progress)}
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

func (s *Service) List(ctx context.Context) ([]Row, error) {
	records, err := s.records(ctx)
	if err != nil {
		return nil, err
	}
	apps := make(map[key]core.Terminal)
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
			k := key{root, t.Labels[commandLabel]}
			current := apps[k]
			if t.State == "live" && current.State == "live" {
				if newer(current, t) {
					apps[k], t = t, current
				}
				siblings = append(siblings, t)
			} else if (root == s.Root() || t.State == "live") && preferred(t, current) {
				apps[k] = t
			}
		}
	}
	metadata, err := s.progress(ctx, runs, apps)
	if err != nil {
		return nil, err
	}
	rows := s.Commands()
	fill := func(row *Row, k key) {
		t, step := apps[k], metadata[k]
		row.Address, row.Live, row.Status, row.run = t.Address, t.State == "live", status(t), t.Labels[runLabel]
		row.Detail = terminalDetail(t)
		if step.State != "" && step.Address == "" && !row.Live && (t.Address == "" || step.run == row.run || newer(runs[step.run], t)) {
			row.Address = ""
			row.run = step.run
			row.Status, row.Detail = step.State, step.Detail
			row.Pending = step.State == "Waiting" || step.State == "Starting"
		} else if step.ignoredFailure(t) {
			row.Status, row.Detail = step.State, step.Detail
		} else if !row.Live && step.run == row.run && step.State == "Stopped" {
			row.Status, row.Detail = step.State, step.Detail
		} else if !row.Live && step.run == row.run && step.State == "Failed" && step.Address != t.Address {
			row.Status, row.Detail = step.State, step.Detail
		} else if t.Address != "" && t.Address == step.Address {
			switch {
			case row.Live && (step.State == "Ready" || step.State == "Starting"):
				row.Status, row.Detail = step.State, step.Detail
			case !row.Live && step.State == "Timed out":
				row.Status, row.Detail = step.State, step.Detail
			case !row.Live && step.State == "Failed" && row.Status != "Stopped":
				row.Status = step.State
				if step.Detail != "Task failed" || row.Detail == "" || t.ExitCode != nil && *t.ExitCode == 0 {
					row.Detail = step.Detail
				}
			case row.Live && (step.State == "Failed" || step.State == "Timed out"):
				row.Detail = step.Detail
			}
		}
		row.setOutput(step, byAddress)
	}
	local := make(map[key]bool, len(rows))
	for i := range rows {
		k := key{s.Root(), rows[i].ID}
		local[k] = true
		fill(&rows[i], k)
	}
	count := len(rows)
	for k := range metadata {
		if _, ok := apps[k]; !ok {
			apps[k] = core.Terminal{}
		}
	}
	for k := range apps {
		if local[k] {
			continue
		}
		row := Row{Root: k.root, ID: k.id}
		fill(&row, k)
		if row.Live || row.Pending || runs[row.run].State == "live" {
			rows = append(rows, row)
		}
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
	return rows, nil
}

// Keep the newest finished state per task, including failures with no application terminal.
func (s *Service) progress(ctx context.Context, runs map[string]core.Terminal, apps map[key]core.Terminal) (map[key]progress, error) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	for run, revision := range s.seen {
		if t, ok := runs[run]; !ok || t.Labels[historyLabel] != revision {
			delete(s.seen, run)
		}
	}
	metadata := make(map[key]progress)
	visible := func(k key, step progress) bool {
		app := apps[k]
		return step.Address != "" || app.State != "live" || app.Labels[readyLabel] != "1" || app.Labels[runLabel] == step.run
	}
	for k, step := range s.finished {
		if _, ok := s.seen[step.run]; ok && visible(k, step) {
			metadata[k] = step
		} else {
			delete(s.finished, k)
		}
	}
	needed := make(map[string]bool)
	for _, t := range apps {
		needed[t.Labels[runLabel]] = true
	}
	merge := func(dst map[key]progress, k key, step progress) {
		if !visible(k, step) {
			return
		}
		old, ok := dst[k]
		if ok && !newer(runs[step.run], runs[old.run]) {
			if old.Address != "" && old.Address == step.Address && len(old.Steps) == 0 {
				old.Steps, old.Omitted = step.Steps, step.Omitted
				dst[k] = old
			}
			return
		}
		if step.Address != "" && step.Address == old.Address && len(step.Steps) == 0 {
			step.Steps, step.Omitted = old.Steps, old.Omitted
		}
		dst[k] = step
	}
	for run, t := range runs {
		root := t.Labels[rootLabel]
		if _, seen := s.seen[run]; seen || t.State != "live" && root != s.Root() && !needed[run] {
			continue
		}
		var doc snapshot
		if _, err := s.client.DocGet(ctx, run, &doc); err != nil {
			return nil, err
		}
		target := key{root, t.Labels[targetLabel]}
		if target.id != "" && doc.Tasks[target.id].State == "" && apps[target].Labels[runLabel] != run {
			if t.State != "live" {
				step := progress{run: run, State: status(t), Detail: terminalDetail(t)}
				merge(s.finished, target, step)
				merge(metadata, target, step)
			} else if !doc.Done {
				merge(metadata, target, progress{run: run, State: "Waiting"})
			}
		}
		for id, step := range doc.Tasks {
			k := key{root, id}
			step.run = run
			if !doc.Done && step.State == "Running" && apps[k].State != "live" {
				step.State, step.Address = "Waiting", ""
			}
			if !doc.Done && t.State != "live" && (step.State == "Waiting" || step.State == "Starting") {
				step.State, step.Detail = "Failed", "Orchestrator interrupted"
			}
			if t.State != "live" {
				merge(s.finished, k, step)
			}
			merge(metadata, k, step)
		}
		if t.State != "live" {
			s.seen[run] = t.Labels[historyLabel]
		}
	}
	return metadata, nil
}

func (s *Service) Attach(ctx context.Context, row Row, in *os.File, out io.Writer) error {
	if !row.Live {
		return fmt.Errorf("%s is not running", row.ID)
	}
	return s.client.Attach(ctx, row.Address, in, out)
}
