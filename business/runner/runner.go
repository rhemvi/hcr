package runner

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sync/atomic"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

type Service struct {
	project project.Project
	client  core.Client
	binary  string

	machines  atomic.Pointer[machineState]
	history   taskHistory
	discovery discoveryCache
}

func New(p project.Project, client core.Client, binary string) *Service {
	return &Service{project: p, client: client, binary: binary, history: newHistory()}
}

func (s *Service) Root() string { return s.project.Root }

func (s *Service) Commands() []Row {
	rows := make([]Row, len(s.project.Tasks))
	for i, t := range s.project.Tasks {
		rows[i] = Row{Root: s.Root(), ID: t.Name, Description: t.Description, Local: true, Status: StatusNotStarted}
	}
	return rows
}

// Watch invalidates the task list when terminal lifecycle or coordinator progress changes.
func (s *Service) Watch(ctx context.Context, refresh func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.watchMachines(ctx, refresh)
	return s.client.Subscribe(ctx, map[string]string{managedLabel: "1"}, []string{"hcr-run-*", registryDocument}, func(kind string) {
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

func (s *Service) Attach(ctx context.Context, row Row, in *os.File, out io.Writer) error {
	if !row.Live {
		return fmt.Errorf("%s is not running", row.ID)
	}
	return s.client.Attach(ctx, row.route(row.Address), in, out)
}
