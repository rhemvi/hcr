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

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

const (
	managedLabel = "hcr.managed"
	rootLabel    = "hcr.root"
	projectLabel = "hcr.project"
	commandLabel = "hcr.command"
	roleLabel    = "hcr.role"
	runLabel     = "hcr.run"
	coordinator  = "coordinator"
	application  = "task"
	probe        = "probe"
	deferred     = "deferred"
)

type Service struct {
	project project.Project
	client  core.Client
	binary  string
}

type Row struct {
	Root, ID, Description, Address, Status, Detail string
	Live, Local, Pending                           bool
	run                                            string
}

func New(p project.Project, client core.Client, binary string) *Service {
	return &Service{project: p, client: client, binary: binary}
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
	var latest core.Terminal
	for _, t := range records {
		root := t.Labels[rootLabel]
		switch t.Labels[roleLabel] {
		case coordinator:
			runs[t.Name] = t
			if root == s.Root() && newer(t, latest) {
				latest = t
			}
		case probe, deferred:
			continue
		default:
			k := key{root, t.Labels[commandLabel]}
			if (root == s.Root() || t.State == "live") && preferred(t, apps[k]) {
				apps[k] = t
			}
		}
	}
	needed := map[string]bool{latest.Name: true}
	for _, t := range apps {
		needed[t.Labels[runLabel]] = true
	}
	metadata := make(map[key]progress)
	for run, t := range runs {
		if !needed[run] && t.State != "live" {
			continue
		}
		var doc snapshot
		if _, err := s.client.DocGet(ctx, run, &doc); err != nil {
			return nil, err
		}
		for id, step := range doc.Tasks {
			k := key{t.Labels[rootLabel], id}
			if old, ok := metadata[k]; ok && !newer(t, runs[old.run]) {
				continue
			}
			step.run = run
			if !doc.Done && t.State != "live" && (step.State == "Waiting" || step.State == "Starting") {
				step.State, step.Detail = "Failed", "Orchestrator interrupted"
			}
			metadata[k] = step
		}
	}
	rows := s.Commands()
	fill := func(row *Row, k key) {
		t, step := apps[k], metadata[k]
		row.Address, row.Live, row.Status, row.run = t.Address, t.State == "live", status(t), t.Labels[runLabel]
		if t.ExitCode != nil {
			row.Detail = fmt.Sprintf("Exit code %d", *t.ExitCode)
		} else if t.Signal != nil {
			row.Detail = fmt.Sprintf("Signal %d", *t.Signal)
		}
		if step.State == "" {
			return
		}
		if step.Address == "" && !row.Live && (t.Address == "" || newer(runs[step.run], t)) {
			row.Address = ""
			row.run = step.run
			row.Status, row.Detail = step.State, step.Detail
			row.Pending = step.State == "Waiting" || step.State == "Starting"
		} else if t.Address != "" && t.Address == step.Address {
			switch {
			case row.Live && (step.State == "Ready" || step.State == "Starting"):
				row.Status, row.Detail = step.State, step.Detail
			case !row.Live && (step.State == "Timed out" || step.State == "Failed" && row.Status == "Completed"):
				row.Status, row.Detail = step.State, step.Detail
			case row.Live && step.State == "Failed":
				row.Detail = step.Detail
			}
		}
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
	slices.SortFunc(rows[count:], func(a, b Row) int { return cmp.Or(strings.Compare(a.Root, b.Root), strings.Compare(a.ID, b.ID)) })
	return rows, nil
}

func (s *Service) Read(ctx context.Context, row Row) (string, error) {
	return s.client.Read(ctx, row.Address)
}

func (s *Service) Attach(ctx context.Context, row Row, in *os.File, out io.Writer) error {
	if !row.Live {
		return fmt.Errorf("%s is not running", row.ID)
	}
	return s.client.Attach(ctx, row.Address, in, out)
}
