package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
)

const DoctorProtocol = "--hcr-doctor-v1"

type DoctorReply struct {
	Version  string `json:"version"`
	Protocol string `json:"protocol"`
	CoreID   string `json:"core_id"`
}

// Probe the same binary and Core session used for remote submissions, without submitting a job.
func CheckMachine(ctx context.Context, client core.Client, machine core.Machine) (string, error) {
	if machine.State != "connected" || machine.ID == "" {
		return "", errors.New("check the Core connection with 'hc machine ls'")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	result, err := client.Exec(ctx, machine.ID, "", []string{"hcr", DoctorProtocol})
	if err != nil {
		if rpc, ok := errors.AsType[*core.RPCError](err); ok && rpc.Kind == "spawn_failed" {
			return "", errors.New("check that hcr is installed on the remote Core's PATH")
		}
		return "", fmt.Errorf("check machine.exec and the remote Core connection: %w", err)
	}
	return checkDoctorReply(machine.ID, result)
}

func checkDoctorReply(id string, result core.ExecResult) (string, error) {
	if *result.Code != 0 && !bytes.Contains(result.Stderr, []byte(DoctorProtocol)) {
		return "", fmt.Errorf("remote hcr exited with code %d; check its PATH and Core socket (HC_SOCKET) on the machine", *result.Code)
	}
	var reply DoctorReply
	if *result.Code != 0 || json.Unmarshal(result.Stdout, &reply) != nil || reply.Protocol != RemoteProtocol ||
		reply.Version == "" || strings.ContainsFunc(reply.Version, func(r rune) bool { return r < '!' || r > '~' }) {
		return "", fmt.Errorf("incompatible remote hcr; update it to a build supporting %s and %s", DoctorProtocol, RemoteProtocol)
	}
	if reply.CoreID != id {
		return "", errors.New("remote hcr resolved a different Core session; check HC_SOCKET and HC_SESSION on the machine")
	}
	return reply.Version, nil
}
