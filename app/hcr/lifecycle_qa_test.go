package main

import (
	"os"
	"strings"
	"testing"
)

func TestQALifecycleSafety(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	q := startQACore(t, qaBinary(t))
	const tasks = `  serve:
    cmds: ['echo started; sleep 60']
    ready: {log: 'started', interval: 40ms, timeout: 5s}
  worker:
    cmds: ['echo working; sleep 60']
    ready: {log: 'working', interval: 40ms, timeout: 5s}
`
	t.Run("stale-taskfile", func(t *testing.T) {
		remote := q.machine(t, "mini")
		s := q.project(t, tasks)
		other := remote.inProject(t, s.Root())
		q.wait(t, qaLaunch(t, s, "serve"), true)
		remote.wait(t, qaLaunch(t, other, "serve"), true)
		local := qaRow(t, s, "serve", "Ready")
		peer := machineRow(t, s, "mini", "serve", "Ready")
		for _, replacement := range []string{
			"version: '3'\ntasks: [",
			"version: '3'\ntasks:\n  removed: {cmds: [echo]}\n",
			"version: '3'\ntasks:\n  serve: {internal: true, cmds: [echo]}\n",
			"version: '3'\ntasks:\n  other: {aliases: [serve], cmds: [echo]}\n",
		} {
			qaFile(t, s.Root(), "Taskfile.yml", replacement)
			if _, err := s.Restart(t.Context(), local); err == nil {
				t.Fatalf("local restart accepted %q", replacement)
			}
			if _, err := other.RestartTask(t.Context(), "serve", "", ""); err == nil {
				t.Fatalf("submission restart accepted %q", replacement)
			}
			if _, err := s.Restart(t.Context(), peer); err == nil {
				t.Fatalf("remote restart accepted %q", replacement)
			}
			if !qaRow(t, s, "serve", "Ready").SameRun(local) || !machineRow(t, s, "mini", "serve", "Ready").SameRun(peer) {
				t.Fatal("preflight failure replaced a running service")
			}
		}
		qaFile(t, s.Root(), "Taskfile.yml", "version: '3'\ntasks:\n"+tasks)
		if _, err := s.Restart(t.Context(), local); err != nil {
			t.Fatal(err)
		}
		if machineRow(t, s, "", "serve", "Ready").SameRun(local) {
			t.Fatal("valid replacement did not start")
		}
	})
	t.Run("stale-local-targets", func(t *testing.T) {
		s := q.project(t, tasks)
		q.wait(t, qaLaunch(t, s, "serve"), true)
		q.wait(t, qaLaunch(t, s, "worker"), true)
		serve := qaRow(t, s, "serve", "Ready")
		worker := qaRow(t, s, "worker", "Ready")
		stale := serve
		stale.Address = worker.Address
		if err := s.Stop(t.Context(), stale); err == nil {
			t.Fatal("stopped an unrelated local task")
		}
		qaRow(t, s, "worker", "Ready")
		plan, err := s.Plan(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Stop(t.Context(), serve); err != nil {
			t.Fatal(err)
		}
		if err := q.client.Remove(t.Context(), serve.Address); err != nil {
			t.Fatal(err)
		}
		if err := s.Shutdown(t.Context(), plan); err == nil || !strings.Contains(err.Error(), serve.Address) {
			t.Fatalf("missing failure for removed terminal: %v", err)
		}
		qaRow(t, s, "worker", "Stopped")
	})
}
