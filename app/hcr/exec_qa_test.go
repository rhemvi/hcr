package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/business/runner"
)

func (q qaCore) remoteCommand(t testing.TB, dir string, success bool, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, q.binary, args...)
	cmd.Env = append(q.env, "ONLY_ON_CALLER=must-not-leak")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if (err == nil) != success || ctx.Err() != nil {
		t.Fatalf("hcr %q: %v: %s", args, err, out)
	}
	return string(out)
}

func remoteReceipt(t testing.TB, out, machine string) string {
	t.Helper()
	_, address, ok := strings.Cut(strings.TrimSpace(out), "("+machine+"/")
	if !ok || !strings.HasSuffix(address, ")") || !strings.HasPrefix(out, "Submitted orchestration hcr-run-") {
		t.Fatalf("bad submission: %q", out)
	}
	return strings.TrimSuffix(address, ")")
}

func (q qaCore) remoteExecution(t *testing.T) {
	a, b := q.machine(t, "mini"), q.machine(t, "work")
	dir := "project with spaces"
	for _, owner := range []qaCore{q, a, b} {
		path := filepath.Join(filepath.Dir(owner.client.Socket), dir)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		qaFile(t, path, "Taskfile.yml", `version: '3'
tasks:
  build:
    cmds:
      - test -z "$ONLY_ON_CALLER"
      - echo '{{.VALUE}}' > value
      - printf '%s\n' {{.CLI_ARGS}} > args
  db:
    cmds: ['echo started >> starts; sleep 60']
    ready: {cmd: 'test -s starts', interval: 50ms, timeout: 5s}
  migrate: {deps: [db], cmds: ['test -s starts; echo migrated >> trace']}
  serve: {cmds: ['echo running; sleep 60']}
  fail: {cmds: ['exit 5']}
  down: {cmds: ['echo done > reserved']}
`)
	}
	root := func(owner qaCore) string { return filepath.Join(filepath.Dir(owner.client.Socket), dir) }
	home := q.inProject(t, root(q))
	left, right := a.inProject(t, root(a)), b.inProject(t, root(b))
	t.Run("remote-home", func(t *testing.T) {
		remoteHome := filepath.Dir(a.client.Socket)
		qaFile(t, remoteHome, "Taskfile.yml", "version: '3'\ntasks:\n  mark: {cmds: ['echo remote > location']}\n")
		out := q.remoteCommand(t, t.TempDir(), true, "--on", "mini", "mark", "--detach")
		a.wait(t, remoteReceipt(t, out, "mini"), true)
		data, err := os.ReadFile(filepath.Join(remoteHome, "location"))
		if err != nil || string(data) != "remote\n" {
			t.Fatalf("unexpected working directory %q: %v", data, err)
		}
	})
	t.Run("submit", func(t *testing.T) {
		out := q.remoteCommand(t, root(q), true, "--on", "mini", "build", "--detach", "-d", dir, "VALUE=two words", "--", "a b", "--on", "work", "$(touch injected)")
		a.wait(t, remoteReceipt(t, out, "mini"), true)
		qaRow(t, left, "build", "Completed")
		qaRow(t, right, "build", "Not started")
		qaRow(t, home, "build", "Not started")
		for name, want := range map[string]string{"value": "two words\n", "args": "a b\n--on\nwork\n$(touch injected)\n"} {
			data, err := os.ReadFile(filepath.Join(root(a), name))
			if err != nil || string(data) != want {
				t.Fatalf("%s: %q %v", name, data, err)
			}
		}
		for _, owner := range []qaCore{q, a, b} {
			if _, err := os.Stat(filepath.Join(root(owner), "injected")); !os.IsNotExist(err) {
				t.Fatal("arguments were interpreted by a shell")
			}
		}
	})
	t.Run("restart", func(t *testing.T) {
		out := q.remoteCommand(t, root(q), true, "serve", "--on=work", "--detach", "-d", root(b))
		remoteReceipt(t, out, "work")
		old := machineRow(t, home, "work", "serve", "Running")
		out = q.remoteCommand(t, root(q), true, "restart", "--on", "work", "-d", root(b), "serve")
		remoteReceipt(t, out, "work")
		next := machineRow(t, home, "work", "serve", "Running")
		if next.SameRun(old) {
			t.Fatal("task did not restart")
		}
		if _, err := home.Restart(t.Context(), old); err == nil {
			t.Fatal("stale restart accepted")
		}
		if _, err := home.Restart(t.Context(), next); err != nil {
			t.Fatal(err)
		}
		current := machineRow(t, home, "work", "serve", "Running")
		if current.SameRun(next) {
			t.Fatal("selected task did not restart")
		}
		if err := home.Stop(t.Context(), current); err != nil {
			t.Fatal(err)
		}
		qaRow(t, home, "serve", "Not started")
		qaRow(t, left, "serve", "Not started")
	})

	t.Run("restart-waiting", func(t *testing.T) {
		url, entered, release := qaGate(t)
		defer release()
		project := a.project(t, `  deploy: {deps: [prepare], cmds: ['echo deployed >> trace']}
  prepare: {cmds: ['curl --noproxy "*" -fsS `+url+`']}
`)
		out := q.remoteCommand(t, root(q), true, "--on", "mini", "-d", project.Root(), "deploy", "--detach")
		run := remoteReceipt(t, out, "mini")
		entered()
		waiting := machineRow(t, home, "mini", "deploy", "Waiting")
		if _, err := home.Restart(t.Context(), waiting); err != nil {
			t.Fatal(err)
		}
		a.wait(t, run, false)
		entered()
		replacement := machineRow(t, home, "mini", "deploy", "Waiting")
		if replacement.SameRun(waiting) {
			t.Fatal("waiting run did not restart")
		}
		release()
		a.wait(t, strings.TrimPrefix(replacement.ControlAddress(), "mini/"), true)
		qaTrace(t, project.Root(), "deployed")
	})
	t.Run("dependencies", func(t *testing.T) {
		for _, host := range []string{"mini", "work", "mini"} {
			owner := a
			if host == "work" {
				owner = b
			}
			out := q.remoteCommand(t, root(q), true, "--on", host, "-d", dir, "migrate", "--detach")
			owner.wait(t, remoteReceipt(t, out, host), true)
		}
		qaTrace(t, root(a), "migrated", "migrated")
		qaTrace(t, root(b), "migrated")
		for _, owner := range []qaCore{a, b} {
			starts, err := os.ReadFile(filepath.Join(root(owner), "starts"))
			if err != nil || string(starts) != "started\n" {
				t.Fatalf("database was not reused: %q, %v", starts, err)
			}
		}
		qaRow(t, home, "db", "Not started")
		first := machineRow(t, home, "mini", "db", "Ready")
		second := machineRow(t, home, "work", "db", "Ready")
		q.remoteCommand(t, root(q), true, "restart", first.Address)
		replacement := machineRow(t, home, "mini", "db", "Ready")
		if replacement.SameRun(first) || !machineRow(t, home, "work", "db", "Ready").SameRun(second) {
			t.Fatal("wrong database restarted")
		}
	})
	t.Run("reserved-and-failure", func(t *testing.T) {
		out := q.remoteCommand(t, root(q), true, "run", "down", "-d", dir, "--on=mini", "--detach")
		a.wait(t, remoteReceipt(t, out, "mini"), true)
		qaRow(t, left, "down", "Completed")
		out = q.remoteCommand(t, root(q), true, "fail", "-d", dir, "--on=mini", "--detach")
		a.wait(t, remoteReceipt(t, out, "mini"), false)
		qaRow(t, left, "fail", "Failed")
		for _, tc := range []struct{ host, dir, task, want string }{
			{"missing", dir, "build", "unknown Core machine"},
			{"mini", "no such directory", "serve", "remote directory"},
			{"work", dir, "no-such-task", "no-such-task"},
		} {
			out = q.remoteCommand(t, root(q), false, "--on", tc.host, "-d", tc.dir, tc.task, "--detach")
			if !strings.Contains(out, tc.want) || strings.Contains(out, "Submitted") {
				t.Errorf("want %q, got %q", tc.want, out)
			}
		}
		q.remoteCommand(t, root(q), false, runner.RemoteProtocol, "different-id", "", "", "--detach", "serve")
		qaRow(t, home, "serve", "Not started")
	})
	t.Run("missing-and-incompatible", func(t *testing.T) {
		bin := t.TempDir()
		for _, program := range []string{"hc", "herdr-core", "sh"} {
			path, err := exec.LookPath(program)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path, filepath.Join(bin, program)); err != nil {
				t.Fatal(err)
			}
		}
		q.machineWithPath(t, "empty", bin)
		for _, want := range []string{"installed", "incompatible"} {
			if want == "incompatible" {
				old := []byte("#!/bin/sh\necho unknown flag: $1 >&2\nexit 1\n")
				if err := os.WriteFile(filepath.Join(bin, "hcr"), old, 0700); err != nil {
					t.Fatal(err)
				}
			}
			out := q.remoteCommand(t, root(q), false, "--on", "empty", "serve", "--detach")
			if !strings.Contains(out, want) {
				t.Fatalf("wanted %q, got %q", want, out)
			}
		}
		qaRow(t, home, "serve", "Not started")
	})
}

// Time submission through both Cores. Wait for each job outside the timer to avoid overlapping runs.
func BenchmarkRemoteSubmission(b *testing.B) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		b.Skip("set HCR_LIVE_QA=1 to benchmark live Core sessions")
	}
	q := startQACore(b, qaBinary(b))
	owner := q.machine(b, "mini")
	project := owner.project(b, "  job: {cmds: ['true']}\n")
	b.ReportAllocs()
	for b.Loop() {
		receipt, err := runner.SubmitRemote(b.Context(), q.client, "mini", project.Root(), []string{"--detach", "job"})
		if err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		owner.wait(b, strings.TrimPrefix(receipt.Address, "mini/"), true)
		b.StartTimer()
	}
}

func (q qaCore) managedWatch(t *testing.T) {
	remote := q.machine(t, "desktop")
	for _, tc := range []struct {
		name    string
		machine string
		owner   qaCore
	}{
		{"local", "", q},
		{"remote", "desktop", remote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := tc.owner.project(t, `  build: {watch: true, aliases: [compile], sources: [input], method: none, cmds: ['echo build >> trace']}
  plain: {cmds: ['echo plain >> trace']}
  serve: {cmds: ['sleep 60']}
`)
			dir := service.Root()
			qaFile(t, dir, "input", "one")
			caller := t.TempDir()
			flags := []string{"-d", dir}
			if tc.machine != "" {
				flags = append(flags, "--on", tc.machine)
			}
			submit := func(args ...string) {
				t.Helper()
				out := q.remoteCommand(t, caller, true, append(flags, args...)...)
				if strings.Count(out, "Watch ignored") != 1 {
					t.Fatalf("%v: %s", args, out)
				}
				_, address, ok := strings.Cut(strings.TrimSpace(out), "(")
				if !ok {
					t.Fatalf("missing receipt: %s", out)
				}
				tc.owner.wait(t, strings.TrimPrefix(strings.TrimSuffix(address, ")"), tc.machine+"/"), true)
			}
			submit("plain", "--watch", "--detach")
			submit("compile", "--detach")
			submit("plain", "build", "--detach")
			qaTrace(t, dir, "plain", "build", "plain", "build")
			row := qaRow(t, service, "build", "Completed")
			receipt, err := service.Start(t.Context(), row)
			if err != nil || !receipt.WatchIgnored {
				t.Fatalf("dashboard start: %+v %v", receipt, err)
			}
			tc.owner.wait(t, receipt.Address, true)
			q.remoteCommand(t, caller, true, append(flags, "serve", "--detach")...)
			control := service
			if tc.machine != "" {
				control = q.inProject(t, caller)
			}
			old := machineRow(t, control, tc.machine, "serve", "Running")
			for _, invalid := range [][]string{{"down", "--detach"}, {"down", "--", "--on", "desktop"}, {"down", "--watch"}, {"--status", "plain", "--detach"}} {
				tc.owner.remoteCommand(t, dir, false, invalid...)
			}
			if !machineRow(t, control, tc.machine, "serve", "Running").SameRun(old) {
				t.Fatal("invalid command stopped running task")
			}
			qaFile(t, dir, "Taskfile.yml", "version: '3'\ntasks:\n  serve: {watch: true, cmds: ['echo restart >> trace']}\n")
			receipt, err = control.Restart(t.Context(), old)
			if err != nil || !receipt.WatchIgnored {
				t.Fatalf("dashboard restart: %+v %v", receipt, err)
			}
			tc.owner.wait(t, strings.TrimPrefix(receipt.Address, tc.machine+"/"), true)
			qaFile(t, dir, "input", "two")
			qaTrace(t, dir, "plain", "build", "plain", "build", "build", "restart")
		})
	}
}
