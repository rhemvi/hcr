package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/business/runner"
)

// Run the normal Core-to-Core protocol over a local pipe with an isolated home and socket.
func (q qaCore) machine(t testing.TB, name string) qaCore {
	t.Helper()
	return q.machineWithPath(t, name, filepath.Dir(q.binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func (q qaCore) machineWithPath(t testing.TB, name, path string) qaCore {
	t.Helper()
	remote := startCoreWithPath(t, q.binary, path)
	offline := filepath.Join(filepath.Dir(remote.client.Socket), "offline")
	via := "test ! -e '" + strings.ReplaceAll(offline, "'", "'\\''") + "' && env -i"
	for _, v := range remote.env {
		via += " '" + strings.ReplaceAll(v, "'", "'\\''") + "'"
	}
	q.hc(t, "machine", "add", "--name", name, "--via", via+" sh -c")
	t.Cleanup(func() { q.hc(t, "machine", "rm", name) })
	q.waitMachine(t, name, "connected")
	return remote
}

func (q qaCore) waitMachine(t testing.TB, name, state string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for {
		machines, err := q.client.Machines(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range machines {
			if m.Name == name && m.State == state {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %s %s, got %+v", name, state, machines)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func machineRow(t testing.TB, s *runner.Service, machine, task, status string) runner.Row {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		rows, machines, err := s.Overview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Machine == machine && row.ID == task && row.Status == runner.Status(status) {
				return row
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("wanted %s %s %s: %+v %+v", machine, task, status, machines, rows)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (q qaCore) remoteTasks(t *testing.T) {
	a, b := q.machine(t, "mini"), q.machine(t, "work")
	t.Run("ownership", func(t *testing.T) {
		local := q.project(t, `  database:
    cmds: ['echo prepared', 'echo started >> trace; sleep 60']
    ready: {cmd: 'true', interval: 50ms, timeout: 5s}
  migrate: {deps: [database], cmds: ['echo migrated']}
  idle: {cmds: ['echo unused']}
`)
		left, right := a.inProject(t, local.Root()), b.inProject(t, local.Root())
		a.wait(t, qaLaunch(t, left, "migrate"), true)
		b.wait(t, qaLaunch(t, right, "migrate"), true)
		mini := machineRow(t, local, "mini", "database", "Ready")
		work := machineRow(t, local, "work", "database", "Ready")
		if mini.Local || work.Local || mini.MachineID == "" || mini.MachineID == work.MachineID || strings.TrimPrefix(mini.Address, "mini/") != strings.TrimPrefix(work.Address, "work/") {
			t.Fatalf("expected same terminal on two machines: %+v %+v", mini, work)
		}
		rows, err := local.List(t.Context())
		if err != nil || len(rows) != 5 {
			t.Fatalf("expected three local commands and two active remote tasks: %v %+v", err, rows)
		}
		qaRow(t, local, "database", "Not started")
		if _, err := local.Start(t.Context(), mini); err == nil {
			t.Fatal("remote launch accepted")
		}
		q.wait(t, qaLaunch(t, local, "migrate"), true)
		qaTrace(t, local.Root(), "started", "started", "started")
		here := qaRow(t, local, "database", "Ready")
		dashboard := newDashboard(local, q.client.Socket)
		defer dashboard.cancel()
		loadRows(dashboard)
		dashboard.key("shift+tab")
		if len(dashboard.rows) != 2 || !dashboard.rows[0].SameRun(mini) || !dashboard.rows[1].SameRun(work) {
			t.Fatalf("Remote should show both remote databases: %+v", dashboard.rows)
		}
		dashboard.key("shift+tab")
		if len(dashboard.rows) != 1 || !dashboard.rows[0].SameRun(here) {
			t.Fatalf("This PC should show only the local database: %+v", dashboard.rows)
		}
		for _, r := range []runner.Row{mini, work, here} {
			if !strings.Contains(q.cli(t, local, "ls"), r.Address) {
				t.Fatalf("missing %s", r.Address)
			}
			steps := local.Read(t.Context(), r, nil)
			if len(steps) != 2 || !strings.Contains(steps[0].Text, "prepared") || steps[1].Address != r.Address || steps[1].Problem != "" || r.Machine != "" && !strings.HasPrefix(steps[0].Address, r.Machine+"/") {
				t.Fatalf("incorrect step routing: %+v", steps)
			}
		}
		q.cli(t, local, "restart", "database")
		restarted := machineRow(t, local, "", "database", "Ready")
		if restarted.SameRun(here) || !machineRow(t, local, "mini", "database", "Ready").SameRun(mini) ||
			!machineRow(t, local, "work", "database", "Ready").SameRun(work) {
			t.Fatal("local restart did not isolate the local run")
		}
		reassigned := mini
		reassigned.MachineID = work.MachineID
		if _, err := local.Restart(t.Context(), reassigned); err == nil {
			t.Fatal("restart accepted a mismatched Core ID")
		}
		q.cli(t, local, "restart", mini.Address)
		replacement := machineRow(t, local, "mini", "database", "Ready")
		if replacement.SameRun(mini) || !machineRow(t, local, "", "database", "Ready").SameRun(restarted) ||
			!machineRow(t, local, "work", "database", "Ready").SameRun(work) {
			t.Fatal("remote restart did not isolate the selected run")
		}
		mini = replacement
		plan, err := local.Plan(t.Context(), true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := local.ShutdownAndClean(t.Context(), plan); err != nil {
			t.Fatal(err)
		}
		qaRow(t, left, "database", "Ready")
		qaRow(t, right, "database", "Ready")
		qaRow(t, left, "migrate", "Completed")
		q.cli(t, local, "kill", mini.Address)
		machineRow(t, left, "", "database", "Stopped")
		qaRow(t, right, "database", "Ready")
		if got := q.cli(t, local, "ls"); strings.Contains(got, "mini/") || !strings.Contains(got, work.Address) {
			t.Fatalf("wrong machine stopped: %s", got)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		gate, entered, release := qaGate(t)
		defer release()
		left := a.project(t, `  deploy: {cmds: [{task: build}, 'echo completed >> trace']}
  build: {cmds: ['curl --noproxy "*" -fsS `+gate+`']}
`)
		right := b.inProject(t, left.Root())
		local := q.inProject(t, left.Root())
		arun := qaLaunch(t, left, "deploy")
		entered()
		brun := qaLaunch(t, right, "deploy")
		entered()
		pending := machineRow(t, local, "mini", "deploy", "Waiting")
		if !pending.Pending || pending.ControlAddress() != "mini/"+arun {
			t.Fatalf("invalid cancellation target: %+v", pending)
		}
		q.cli(t, local, "kill", pending.ControlAddress())
		a.wait(t, arun, false)
		qaRow(t, right, "deploy", "Waiting")
		release()
		b.wait(t, brun, true)
		qaTrace(t, left.Root(), "completed")
		rows, err := local.List(t.Context())
		if err != nil || slices.ContainsFunc(rows, func(row runner.Row) bool { return row.Machine != "" }) {
			t.Fatalf("finished tasks visible: %v %+v", err, rows)
		}
	})
	t.Run("events", func(t *testing.T) {
		gate, entered, release := qaGate(t)
		defer release()
		left := a.project(t, `  demo: {cmds: ['curl --noproxy "*" -fsS `+gate+`']}
`)
		local := q.inProject(t, left.Root())
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		changes := make(chan struct{}, 1)
		done := make(chan error, 1)
		go func() {
			done <- local.Watch(ctx, func() {
				select {
				case changes <- struct{}{}:
				default:
				}
			})
		}()
		await := func(live bool) {
			t.Helper()
			for {
				select {
				case <-changes:
					rows, err := local.List(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if slices.ContainsFunc(rows, func(row runner.Row) bool { return row.Machine == "mini" && row.ID == "demo" && row.Live }) == live {
						return
					}
				case <-ctx.Done():
					t.Fatalf("no remote live=%v event", live)
				}
			}
		}
		await(false)
		run := qaLaunch(t, left, "demo")
		entered()
		await(true)
		release()
		a.wait(t, run, true)
		await(false)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("watch shutdown: %v", err)
		}
	})

	t.Run("disconnect", func(t *testing.T) {
		local := q.project(t, `  db: {cmds: ['echo active; sleep 60']}
`)
		left, right := a.inProject(t, local.Root()), b.inProject(t, local.Root())
		for _, s := range []*runner.Service{left, right, local} {
			qaLaunch(t, s, "db")
		}
		before := machineRow(t, local, "mini", "db", "Running")
		machineRow(t, local, "work", "db", "Running")
		machineRow(t, local, "", "db", "Running")
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		changes := make(chan struct{}, 1)
		go func() {
			_ = local.Watch(ctx, func() {
				select {
				case changes <- struct{}{}:
				default:
				}
			})
		}()
		await := func(online bool) {
			t.Helper()
			for {
				select {
				case <-ctx.Done():
					t.Fatalf("machine not reconciled, online=%v", online)
				case <-changes:
					rows, machines, err := local.Overview(ctx)
					if err != nil {
						t.Fatal(err)
					}
					found := map[string]runner.Row{}
					for _, r := range rows {
						if r.Live && r.ID == "db" {
							found[r.Machine] = r
						}
					}
					if !found[""].Live || !found["work"].Live {
						t.Fatalf("disconnected healthy machines: %+v", rows)
					}
					if online && found["mini"].SameRun(before) && !slices.ContainsFunc(machines, func(m runner.MachineStatus) bool { return !m.Available() }) {
						return
					}
					if !online && !found["mini"].Live && slices.ContainsFunc(machines, func(m runner.MachineStatus) bool {
						return m.Name == "mini" && m.State == "unreachable"
					}) {
						return
					}
				}
			}
		}
		await(true)
		dir := filepath.Dir(a.client.Socket)
		qaFile(t, dir, "offline", "")
		a.hc(t, "server", "restart")
		q.waitMachine(t, "mini", "unreachable")
		await(false)
		out := q.remoteCommand(t, local.Root(), false, "--on", "mini", "-d", left.Root(), "db", "--detach")
		if !strings.Contains(out, "unreachable") {
			t.Fatalf("unexpected offline response: %q", out)
		}
		if err := os.Remove(filepath.Join(dir, "offline")); err != nil {
			t.Fatal(err)
		}
		await(true)
		q.hc(t, "machine", "rename", "mini", "renamed")
		defer q.hc(t, "machine", "rename", "renamed", "mini")
		renamed := machineRow(t, local, "renamed", "db", "Running")
		if !renamed.SameRun(before) || !strings.HasPrefix(renamed.Address, "renamed/") {
			t.Fatal(renamed)
		}
		if err := local.Stop(t.Context(), before); err == nil {
			t.Fatal("stale alias allowed to stop a task")
		}
		if _, err := local.Restart(t.Context(), before); err == nil {
			t.Fatal("stale alias allowed to restart a task")
		}
		qaRow(t, left, "db", "Running")
	})
}

// Measure the full list and coordinator RPC path with one live job per isolated Core.
func BenchmarkCoreOverview(b *testing.B) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		b.Skip("set HCR_LIVE_QA=1 to benchmark live Core sessions")
	}
	binary := qaBinary(b)
	for _, count := range []int{1, 3} {
		b.Run(fmt.Sprintf("%d-cores", count), func(b *testing.B) {
			q := startQACore(b, binary)
			local := q.project(b, `  job: {cmds: ['sleep 120']}
`)
			qaLaunch(b, local, "job")
			machineRow(b, local, "", "job", "Running")
			for i := 1; i < count; i++ {
				name := fmt.Sprintf("box%d", i)
				remote := q.machine(b, name)
				qaLaunch(b, remote.inProject(b, local.Root()), "job")
				machineRow(b, local, name, "job", "Running")
			}
			b.ReportAllocs()
			for b.Loop() {
				rows, machines, err := local.Overview(b.Context())
				if err != nil || slices.ContainsFunc(machines, func(m runner.MachineStatus) bool { return !m.Available() }) || len(rows) != count {
					b.Fatalf("got %d tasks: %+v %v", len(rows), machines, err)
				}
			}
		})
	}
}
