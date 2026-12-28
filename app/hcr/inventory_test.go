package main

import (
	"context"
	"testing"

	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestLifecycleRejectsUnsafeScope(t *testing.T) {
	for _, args := range [][]string{
		{"down", "--", "web"}, {"kill", "web", "--", "other"}, {"restart", "web", "--", "extra"}, {"attach", "web", "--", "ignored"},
		{"--dry", "down"}, {"kill-all", "--summary"}, {"--status", "kill", "api"}, {"-n", "logs", "api"}, {"--list", "clean-history"},
		{"kill-all", "--color=false"}, {"-c", "down"}, {"clean-history", "-c"}, {"attach", "api", "--color"}, {"kill", "-c", "api"},
		{"ls", "-d", "."}, {"--dir=.", "ls", "--json"}, {"-y", "doctor"}, {"doctor", "--yes"},
		{"--detach", "--list"}, {"--dry", "build", "--detach"}, {"run", "build", "--all=false"}, {"--clean=false", "build"},
		{"down", "--force"}, {"kill-all", "--watch"}, {"kill-all", "--detach"}, {"clean-history", "--parallel"}, {"kill", "api", "--detach"}, {"restart", ""}, {"ls", "--detach"}, {"ls", "extra"},
	} {
		err := runCLI(t.Context(), args, func() (core.Client, error) {
			t.Fatalf("unsafe command reached Core: %q", args)
			return core.Client{}, nil
		}, "")
		if err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestLocalRefreshDuringRemoteRead(t *testing.T) {
	m := setup(&tasks{})
	defer m.cancel()
	machines := []runner.MachineStatus{{Name: "mini", ID: "one", State: "connected"}}
	update := func(local runner.Row, remoteTask string) listed {
		return listed{inventory: runner.Inventory{Rows: []runner.Row{local}, Machines: machines, Remotes: func(context.Context) ([]runner.Row, []runner.MachineStatus, error) {
			return []runner.Row{{Machine: "mini", MachineID: "one", Root: "/srv/web", ID: remoteTask, Live: true, Status: runner.StatusRunning}}, machines, nil
		}}}
	}
	slow := m.applyList(update(web, "old"))
	if slow == nil || len(m.rows) != 1 || m.rows[0] != web {
		t.Fatalf("local inventory waited for remote: %+v", m.rows)
	}
	if next := m.applyList(update(api, "replaced")); next != nil {
		t.Fatal("overlapping remote refresh")
	}
	if next := m.applyList(update(api, "latest")); next != nil || len(m.rows) != 1 || m.rows[0] != api {
		t.Fatalf("local updates stalled: %+v", m.rows)
	}
	latest := m.applyRemote(slow().(remoteListed))
	if latest == nil || m.rows[0] != api {
		t.Fatalf("late result overwrote current local state: %+v", m.rows)
	}
	m.applyRemote(latest().(remoteListed))
	if len(m.rows) != 2 || m.rows[1].ID != "latest" || m.remoteListing {
		t.Fatalf("lost coalesced remote change: %+v", m.rows)
	}
	stale := m.applyList(update(api, "stale"))
	m.applyList(listed{inventory: runner.Inventory{Rows: []runner.Row{web}}})
	m.applyRemote(stale().(remoteListed))
	if len(m.rows) != 1 || m.rows[0] != web {
		t.Fatalf("resurrected removed machine: %+v", m.rows)
	}
}
