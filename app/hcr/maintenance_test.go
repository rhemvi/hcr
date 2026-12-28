package main

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestMaintenanceScope(t *testing.T) {
	for _, command := range []string{
		"down --on desktop", "clean-history --on desktop", "clean-history build --on desktop",
		"kill-all --on desktop -d /srv", "kill-all --on desktop --all", "kill-all --on desktop --detach",
		"kill-all --on desktop -- yes", "kill-all --on desktop --yes", "kill-all --on desktop --on other",
		"clean-history --on desktop --all -d /srv", "clean-history --on desktop --all build",
		"clean-history --on desktop -d /srv --clean", "clean-history --on desktop -d /srv -- --all",
		"down --on desktop -d /srv --watch", "down --on desktop -d /srv -- extra", "down --on desktop -d /srv --global",
		"clean-history --all -- --on desktop", "kill-all --clean -- --on desktop",
	} {
		err := runCLI(t.Context(), strings.Fields(command), func() (core.Client, error) { t.Fatalf("%s reached Core", command); return core.Client{}, nil }, "")
		if err == nil {
			t.Errorf("accepted %s", command)
		}
	}
	for _, command := range []string{"down --on desktop -d /srv", "--on desktop clean-history --all", "clean-history build -d repo --on desktop", "kill-all --on desktop --clean"} {
		o, err := parse(strings.Fields(command), io.Discard)
		if err != nil || o.operation == nil || o.on != "desktop" {
			t.Errorf("%s: %+v %v", command, o.operation, err)
		}
	}
}

func (q qaCore) remoteMaintenance(t *testing.T) {
	desktop, other := q.machine(t, "desktop"), q.machine(t, "other")
	const tasks = `  serve: {cmds: ['sleep 120']}
  build: {cmds: ['echo retained']}
  test: {cmds: ['echo test']}
`
	local := q.project(t, tasks)
	dir := local.Root()
	target := desktop.inProject(t, dir)
	peer := other.inProject(t, dir)
	second := desktop.project(t, tasks)
	for _, entry := range []struct {
		owner   qaCore
		service *runner.Service
	}{{q, local}, {desktop, target}, {other, peer}, {desktop, second}} {
		entry.owner.wait(t, qaLaunch(t, entry.service, "build"), true)
		qaLaunch(t, entry.service, "serve")
		machineRow(t, entry.service, "", "serve", "Running")
	}
	localRun := qaRow(t, local, "serve", "Running")
	peerRun := qaRow(t, peer, "serve", "Running")
	checkIsolation := func() {
		t.Helper()
		for service, old := range map[*runner.Service]runner.Row{local: localRun, peer: peerRun} {
			if !qaRow(t, service, "serve", "Running").SameRun(old) {
				t.Fatal("unrelated run changed")
			}
			row := qaRow(t, service, "build", "Completed")
			steps := service.Read(t.Context(), row, nil)
			if len(steps) != 1 || !strings.Contains(steps[0].Text, "retained") {
				t.Fatalf("unrelated logs lost: %+v", steps)
			}
		}
	}
	command := func(answer string, success bool, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, q.binary, args...)
		cmd.Dir, cmd.Env, cmd.Stdin = dir, q.env, strings.NewReader(answer)
		out, err := cmd.CombinedOutput()
		if (err == nil) != success || ctx.Err() != nil {
			t.Fatalf("%v: %s %v", args, out, err)
		}
		checkIsolation()
		return string(out)
	}
	localID, err := q.client.Identity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	desktopID, err := desktop.client.Identity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []runner.Maintenance{{Action: "down", Dir: dir}, {Action: "clean-history", All: true}} {
		for _, id := range []string{localID, desktopID} {
			if _, err := local.Maintain(t.Context(), request, id, localID, ""); err == nil {
				t.Fatal("remote operation accepted a local or misrouted session")
			}
			checkIsolation()
		}
	}
	for _, args := range [][]string{{"down", "--on", "missing", "-d", dir}, {"clean-history", "--all", "--on", "missing"}, {"kill-all", "--clean", "--on", "missing"}, {"down", "--on", "desktop", "-d", dir + "/missing"}} {
		command("yes\n", false, args...)
	}
	desktop.wait(t, qaLaunch(t, target, "test"), true)
	command("", true, "clean-history", "build", "--on", "desktop", "-d", dir)
	qaRow(t, target, "build", "Not started")
	qaRow(t, target, "test", "Completed")
	qaRow(t, target, "serve", "Running")
	command("", true, "--on", "desktop", "-d", dir, "clean-history")
	qaRow(t, target, "test", "Not started")
	qaRow(t, second, "build", "Completed")
	command("", true, "down", "-d", dir, "--on", "desktop")
	machineRow(t, target, "", "serve", "Stopped")
	qaRow(t, second, "serve", "Running")
	command("", true, "clean-history", "--all", "--on", "desktop")
	qaRow(t, second, "build", "Not started")
	qaRow(t, second, "serve", "Running")
	desktop.wait(t, qaLaunch(t, second, "test"), true)
	for _, answer := range []string{"", "n\n"} {
		out := command(answer, true, "kill-all", "--on", "desktop", "--clean")
		if !strings.Contains(out, "desktop") || !strings.Contains(out, second.Root()) || !strings.Contains(out, "serve") || strings.Contains(out, dir) {
			t.Fatalf("bad preview %s", out)
		}
		qaRow(t, second, "serve", "Running")
		qaRow(t, second, "test", "Completed")
	}
	operation := runner.Maintenance{Action: "kill-all", Clean: true}
	preview, err := operation.Remote(t.Context(), q.client, "desktop", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := operation.Remote(t.Context(), q.client, "other", &preview); err == nil {
		t.Fatal("accepted different machine")
	}
	qaLaunch(t, target, "serve")
	machineRow(t, target, "", "serve", "Running")
	if _, err := operation.Remote(t.Context(), q.client, "desktop", &preview); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("stale confirmation: %v", err)
	}
	qaRow(t, target, "serve", "Running")
	qaRow(t, second, "serve", "Running")
	checkIsolation()
	command("yes\n", true, "kill-all", "--on", "desktop")
	machineRow(t, second, "", "serve", "Stopped")
	machineRow(t, target, "", "serve", "Stopped")
	qaRow(t, second, "test", "Completed")
	command("y\n", true, "kill-all", "--on", "desktop", "--clean")
	qaRow(t, second, "test", "Not started")
	qaLaunch(t, target, "serve")
	machineRow(t, target, "", "serve", "Running")
	command("yes\n", true, "--on", "desktop", "kill-all", "--clean")
	qaRow(t, target, "serve", "Not started")
	qaFile(t, filepath.Dir(desktop.client.Socket), "offline", "")
	desktop.hc(t, "server", "restart")
	q.waitMachine(t, "desktop", "unreachable")
	for _, args := range [][]string{{"down", "--on", "desktop", "-d", dir}, {"clean-history", "--all", "--on", "desktop"}, {"kill-all", "--clean", "--on", "desktop"}} {
		if out := command("yes\n", false, args...); !strings.Contains(out, "unreachable") {
			t.Fatalf("expected offline machine: %s", out)
		}
	}
}
