package runner

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/rhemvi/hcr/foundation/core"
)

const MaintenanceProtocol = "--hcr-maintenance-v1"

type Maintenance struct {
	Action string
	Dir    string
	Task   string
	All    bool
	Clean  bool
}

type MaintenanceResult struct {
	MachineID    string
	Preview      string
	Confirmation string
	Cleaned      bool
}

func (m Maintenance) Validate() error {
	project := strings.TrimSpace(m.Dir) != ""
	switch m.Action {
	case "down":
		if !project || m.Task != "" || m.All || m.Clean {
			return errors.New("usage: hcr down --on MACHINE -d DIR")
		}
	case "clean-history":
		if m.Clean || m.All && (m.Dir != "" || m.Task != "") || !m.All && !project {
			return errors.New("usage: hcr clean-history --on MACHINE (-d DIR [TASK] | --all)")
		}
	case "kill-all":
		if m.Dir != "" || m.Task != "" || m.All {
			return errors.New("usage: hcr kill-all --on MACHINE [--clean]")
		}
	default:
		return errors.New("invalid remote maintenance operation")
	}
	return nil
}

// Recheck the alias before applying a preview and route by permanent Core ID.
func (m Maintenance) Remote(ctx context.Context, client core.Client, name string, approved *MaintenanceResult) (MaintenanceResult, error) {
	var result MaintenanceResult
	if err := m.Validate(); err != nil {
		return result, err
	}
	target, err := connectedMachine(ctx, client, name)
	if err != nil {
		return result, err
	}
	local, err := client.Identity(ctx)
	if err != nil {
		return result, err
	}
	if target.ID == local {
		return result, errors.New("refusing to target the local Core session with --on")
	}
	confirmation := ""
	if approved != nil {
		if m.Action != "kill-all" || approved.MachineID != target.ID || approved.Confirmation == "" {
			return result, errors.New("remote machine changed or preview missing, run kill-all again")
		}
		confirmation = approved.Confirmation
	}
	data, err := json.Marshal(m)
	if err != nil {
		return result, err
	}
	response, err := client.Exec(ctx, target.ID, m.Dir, []string{"hcr", MaintenanceProtocol, target.ID, local, confirmation, string(data)})
	if err != nil {
		return result, fmt.Errorf("%q: remote %s unconfirmed, check the machine before retrying: %w", name, m.Action, err)
	}
	if *response.Code != 0 {
		return result, remoteError(name, response, MaintenanceProtocol)
	}
	if err := json.Unmarshal(response.Stdout, &result); err != nil || result.MachineID != target.ID || strings.ContainsFunc(result.Preview, func(r rune) bool { return r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) }) {
		return MaintenanceResult{}, fmt.Errorf("%q: invalid remote %s response, check the machine before retrying", name, m.Action)
	}
	return result, nil
}

// Bind confirmation to the exact runs shown, independent of inventory order.
func (plan Shutdown) confirmation(machine string, clean bool) string {
	var entries []string
	for _, group := range [][]core.Terminal{plan.coordinators, plan.terminals} {
		for _, t := range group {
			entries = append(entries, fmt.Sprintf("%q %q %q %q %q %d", t.Address, t.Labels[rootLabel], t.Labels[commandLabel], t.Labels[roleLabel], t.Labels[runLabel], t.CreatedMS))
		}
	}
	slices.Sort(entries)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q %t %q", machine, clean, entries))))
}

func (s *Service) Maintain(ctx context.Context, m Maintenance, machine, caller, confirmation string) (MaintenanceResult, error) {
	var result MaintenanceResult
	if err := m.Validate(); err != nil {
		return result, err
	}
	id, err := s.client.Identity(ctx)
	if err != nil {
		return result, err
	}
	if id != machine || caller == "" || id == caller {
		return result, errors.New("refusing maintenance on a different or local Core session")
	}
	result.MachineID = id
	switch m.Action {
	case "down":
		err = s.Down(ctx)
	case "clean-history":
		result.Cleaned, err = s.CleanHistory(ctx, HistoryScope{Root: s.Root(), Task: m.Task, All: m.All})
	case "kill-all":
		plan, planErr := s.Plan(ctx, true)
		if planErr != nil {
			return result, planErr
		}
		token := plan.confirmation(id, m.Clean)
		if confirmation == "" {
			var preview strings.Builder
			plan.Preview(&preview)
			result.Preview = preview.String()
			if !plan.Empty() || m.Clean {
				result.Confirmation = token
			}
			return result, nil
		}
		if confirmation != token {
			return result, errors.New("remote runs changed, review a new kill-all preview")
		}
		if m.Clean {
			result.Cleaned, err = s.ShutdownAndClean(ctx, plan)
		} else {
			err = s.Shutdown(ctx, plan)
		}
	}
	return result, err
}
