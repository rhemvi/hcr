package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/business/runner"
)

func TestQAInventory(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	q := startQACore(t, qaBinary(t))
	measured, meter := q.metered(t)
	meter.silenceEvents = true
	local := measured.project(t, `  web: {cmd: 'sleep 60'}
  idle: {cmd: 'echo unused'}
`)
	read := func() listing {
		t.Helper()
		out := q.cli(t, local, "-d", local.Root(), "ls", "--json")
		var result listing
		if err := json.Unmarshal([]byte(out), &result); err != nil || result.Tasks == nil || result.Machines == nil {
			t.Fatalf("invalid JSON listing: %q, %v", out, err)
		}
		return result
	}
	if result := read(); len(result.Tasks) != 0 || len(result.Machines) != 0 {
		t.Fatal(result)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	refresh := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = local.Watch(ctx, func() {
			select {
			case refresh <- struct{}{}:
			default:
			}
		})
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-refresh:
	case <-ctx.Done():
		t.Fatal("missing initial inventory")
	}
	if _, machines, err := local.Overview(ctx); err != nil || len(machines) != 0 {
		t.Fatalf("initial: %v %v", machines, err)
	}
	remote := q.machine(t, "mini")
	for {
		select {
		case <-refresh:
		case <-ctx.Done():
			t.Fatal("first machine not detected without events")
		}
		_, machines, err := local.Overview(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(machines) == 1 && machines[0].Available() {
			break
		}
	}
	cancel()
	<-done
	left := q.inProject(t, local.Root())
	right := remote.inProject(t, local.Root())
	qaLaunch(t, left, "web")
	qaLaunch(t, right, "web")
	here := machineRow(t, left, "", "web", "Running")
	there := machineRow(t, left, "mini", "web", "Running")
	result := read()
	if len(result.Tasks) != 2 || len(result.Machines) != 1 || result.Machines[0].Live != 1 || result.Tasks[0].Terminal != here.Address || result.Tasks[1].Terminal != there.Address || result.Tasks[1].Machine != "mini" || result.Tasks[1].Root != local.Root() || result.Tasks[1].State != runner.StatusRunning || result.Tasks[1].CreatedMS == 0 {
		t.Fatalf("incorrect active listing: %+v", result)
	}
	dir := filepath.Dir(remote.client.Socket)
	qaFile(t, dir, "offline", "")
	remote.hc(t, "server", "restart")
	q.waitMachine(t, "mini", "unreachable")
	result = read()
	if len(result.Tasks) != 1 || result.Tasks[0].Terminal != here.Address || len(result.Machines) != 1 || result.Machines[0].State != "unreachable" {
		t.Fatalf("missing unavailable machine: %+v", result)
	}
	if out := q.cli(t, local, "ls"); !strings.Contains(out, "mini unreachable") || !strings.Contains(out, here.Address) {
		t.Fatalf("incomplete inventory was silent: %s", out)
	}
}
