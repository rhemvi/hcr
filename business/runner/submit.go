package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/rhemvi/hcr/foundation/core"
)

const RemoteProtocol = "--hcr-remote-v1"

type Submission struct {
	WatchIgnored bool   `json:"watch_ignored,omitempty"`
	Name         string `json:"name"`
	Address      string `json:"address"`
}

func SubmitRemote(ctx context.Context, client core.Client, name, dir string, argv []string) (Submission, error) {
	return submitRemote(ctx, client, name, dir, argv, Row{})
}

func submitRemote(ctx context.Context, client core.Client, name, dir string, argv []string, expected Row) (Submission, error) {
	target, err := connectedMachine(ctx, client, name)
	if err != nil {
		return Submission{}, err
	}
	if expected.Machine != "" && target.ID != expected.MachineID {
		return Submission{}, fmt.Errorf("machine %q has changed, refresh before restarting", name)
	}
	address := strings.TrimPrefix(expected.ControlAddress(), name+"/")
	command := []string{"hcr", RemoteProtocol, target.ID, address, expected.run}
	result, err := client.Exec(ctx, target.ID, dir, append(command, argv...))
	if err != nil {
		if rpc, ok := errors.AsType[*core.RPCError](err); ok && rpc.Kind == "spawn_failed" {
			return Submission{}, fmt.Errorf("%s: check the remote directory and that hcr is installed on Core's PATH: %w", name, err)
		}
		return Submission{}, fmt.Errorf("%s: remote submission unconfirmed, check hcr ls before retrying: %w", name, err)
	}
	return parseSubmission(name, result)
}

func connectedMachine(ctx context.Context, client core.Client, name string) (core.Machine, error) {
	machines, err := client.Machines(ctx)
	if err != nil {
		return core.Machine{}, err
	}
	for _, m := range machines {
		if m.Name != name || name == "" || m.ID == "" {
			continue
		}
		if m.State != "connected" {
			return core.Machine{}, fmt.Errorf("machine %q is %s, check hc machine ls", name, m.State)
		}
		return m, nil
	}
	return core.Machine{}, fmt.Errorf("unknown Core machine %q, check hc machine ls", name)
}

var (
	submittedRun     = regexp.MustCompile(`^hcr-run-[0-9a-f]{24}$`)
	submittedAddress = regexp.MustCompile(`^t[1-9][0-9a-z]*$`)
)

func parseSubmission(name string, result core.ExecResult) (Submission, error) {
	if *result.Code != 0 {
		return Submission{}, remoteError(name, result, RemoteProtocol)
	}
	var receipt Submission
	if err := json.Unmarshal(result.Stdout, &receipt); err != nil || !submittedRun.MatchString(receipt.Name) || !submittedAddress.MatchString(receipt.Address) {
		return Submission{}, fmt.Errorf("%s: invalid remote HCR response, check hcr ls before retrying", name)
	}
	receipt.Address = name + "/" + receipt.Address
	return receipt, nil
}

// Restart only a task declared in this project's Taskfile. A dashboard request also pins the selected run.
func (s *Service) RestartTask(ctx context.Context, id, address, run string) (Submission, error) {
	row, err := s.Find(ctx, id)
	if err != nil {
		return Submission{}, err
	}
	if !row.Local || row.ID != id || row.Machine != "" {
		return Submission{}, fmt.Errorf("%q is not a task in %s", id, s.Root())
	}
	if address != "" && (!row.Live && !row.Pending || row.ControlAddress() != address || row.run != run) {
		return Submission{}, fmt.Errorf("task %q changed, refresh before restarting", id)
	}
	return s.restart(ctx, row)
}

func (r Row) CanRestart() bool {
	if r.Machine == "" {
		return r.Local
	}
	return r.MachineID != "" && r.Instance == "" && (r.Live || r.Pending) &&
		strings.HasPrefix(r.ControlAddress(), r.Machine+"/") && !strings.HasPrefix(r.ID, "-")
}

func remoteError(name string, result core.ExecResult, protocol string) error {
	detail := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, string(result.Stderr)))
	if strings.Contains(detail, protocol) {
		return fmt.Errorf("%s: incompatible remote hcr, update it to a build supporting %s", name, protocol)
	}
	if detail == "" {
		detail = fmt.Sprintf("hcr exited with code %d", *result.Code)
	}
	return fmt.Errorf("%s: %s", name, detail)
}
