package runner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/rhemvi/hcr/foundation/core"
)

const registryDocument = "hcr-projects-v1"

type RegisteredProject struct {
	MachineID string `json:"machine_id"`
	Machine   string `json:"machine"`
	Root      string `json:"root"`
}

type Registry struct {
	Client core.Client
}

func unsafeText(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

func validRoot(root string) bool {
	return filepath.IsAbs(root) && filepath.Clean(root) == root && strings.IndexFunc(root, unsafeText) < 0
}

func (r Registry) load(ctx context.Context) ([]RegisteredProject, uint64, error) {
	var projects []RegisteredProject
	version, err := r.Client.DocGet(ctx, registryDocument, &projects)
	if err != nil {
		return nil, 0, fmt.Errorf("read HCR projects: %w", err)
	}
	for _, p := range projects {
		if p.MachineID == "" || p.Machine == "" || strings.Contains(p.MachineID, "/") || strings.IndexFunc(p.MachineID, unsafeText) >= 0 || strings.IndexFunc(p.Machine, unsafeText) >= 0 || !validRoot(p.Root) {
			return nil, 0, fmt.Errorf("invalid remote project in %s", registryDocument)
		}
	}
	return projects, version, nil
}

func (s *Service) registered(ctx context.Context) ([]RegisteredProject, error) {
	projects, _, err := (Registry{Client: s.client}).load(ctx)
	return projects, err
}

// Resolve aliases from Core, not the name saved before a rename or reassignment.
func (r Registry) List(ctx context.Context, name string) ([]RegisteredProject, error) {
	projects, _, err := r.load(ctx)
	if err != nil || len(projects) == 0 {
		return projects, err
	}
	machines, err := r.Client.Machines(ctx)
	if err != nil {
		return nil, err
	}
	matches := projects[:0]
	for _, p := range projects {
		current := ""
		for _, m := range machines {
			if m.ID == p.MachineID {
				current = m.Name
				break
			}
		}
		if name != "" && name != current && name != p.MachineID {
			continue
		}
		if current == "" {
			p.Machine += " (missing)"
		} else {
			p.Machine = current
		}
		matches = append(matches, p)
	}
	return matches, nil
}

func (r Registry) Add(ctx context.Context, name, dir string) (RegisteredProject, error) {
	machine, err := connectedMachine(ctx, r.Client, name)
	if err != nil {
		return RegisteredProject{}, err
	}
	data, err := discoverRemote(ctx, r.Client, machine.ID, dir)
	if err != nil {
		return RegisteredProject{}, fmt.Errorf("discover project on %s: %w", name, err)
	}
	p := RegisteredProject{MachineID: machine.ID, Machine: machine.Name, Root: data.Root}
	return p, r.update(ctx, p, true)
}

func (r Registry) Remove(ctx context.Context, name, root string) (RegisteredProject, error) {
	projects, err := r.List(ctx, name)
	if err != nil {
		return RegisteredProject{}, err
	}
	var target RegisteredProject
	for _, p := range projects {
		if root != "" && p.Root != root {
			continue
		}
		if target.MachineID != "" {
			return RegisteredProject{}, fmt.Errorf("multiple projects on %q; specify the path shown by hcr project ls", name)
		}
		target = p
	}
	if target.MachineID == "" {
		return target, fmt.Errorf("no matching project on %q; use the machine ID and path shown by hcr project ls", name)
	}
	return target, r.update(ctx, target, false)
}

// Retry only a rejected compare-and-set, always against the originally selected machine and path.
func (r Registry) update(ctx context.Context, target RegisteredProject, add bool) error {
	for attempt := 0; ; attempt++ {
		projects, version, err := r.load(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(projects, func(p RegisteredProject) bool {
			return p.MachineID == target.MachineID && p.Root == target.Root
		})
		switch {
		case !add && i < 0:
			return errors.New("project already removed")
		case !add:
			projects = slices.Delete(projects, i, i+1)
		case i < 0:
			projects = append(projects, target)
		case projects[i] == target:
			return nil
		default:
			projects[i] = target
		}
		_, err = r.Client.DocSet(ctx, registryDocument, version, projects)
		if err == nil {
			return nil
		}
		if rpc, ok := errors.AsType[*core.RPCError](err); !ok || rpc.Kind != "conflict" || attempt >= 3 {
			return fmt.Errorf("save HCR projects: %w", err)
		}
	}
}
