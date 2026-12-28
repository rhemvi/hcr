package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rhemvi/hcr/business/runner"
)

func TestQARegisteredProjects(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	q := startQACore(t, qaBinary(t))
	remote := q.machine(t, "mini")
	local := q.inProject(t, t.TempDir())
	home := filepath.Dir(remote.client.Socket)
	root := filepath.Join(home, "remote project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	qaFile(t, root, "Taskfile.yml", `version: '3'
tasks:
  down:
    desc: remote build
    cmds: ['echo remote-result', 'echo done >> trace']
  unused: {cmds: ['exit 1']}
`)
	project := func(success bool, args ...string) string {
		t.Helper()
		return q.remoteCommand(t, local.Root(), success, append([]string{"project"}, args...)...)
	}
	project(false, "add", "--on", "mini", t.TempDir())
	project(true, "add", "--on", "mini", "link")
	project(true, "add", "--on", "mini", root)
	idle := machineRow(t, local, "mini", "down", "Not started")
	if !idle.Registered || idle.Local || !idle.CanStart() || idle.Root != root || idle.Description != "remote build" || idle.MachineID == "" {
		t.Fatalf("bad remote command: %+v", idle)
	}
	if list := project(true, "ls"); strings.Count(list, root) != 1 || !strings.Contains(list, idle.MachineID) {
		t.Fatalf("expected one canonical registration: %s", list)
	}
	if _, err := local.Start(t.Context(), idle); err != nil {
		t.Fatal(err)
	}
	finished := machineRow(t, local, "mini", "down", "Completed")
	if !finished.Registered || !finished.CanStart() || !strings.HasPrefix(finished.Address, "mini/") {
		t.Fatalf("lost completed registered task: %+v", finished)
	}
	if steps := local.Read(t.Context(), finished, nil); len(steps) != 2 || !strings.Contains(steps[0].Text, "remote-result") || !strings.HasPrefix(steps[0].Address, "mini/") {
		t.Fatalf("missing finished remote logs: %+v", steps)
	}
	qaTrace(t, root, "done")
	qaFile(t, home, "Taskfile.yml", "version: '3'\ntasks:\n  other: {cmds: ['echo other']}\n")
	project(true, "add", "--on", "mini")
	project(false, "remove", "--on", "mini")
	project(true, "remove", "--on", "mini", home)
	q.hc(t, "machine", "rename", "mini", "renamed")
	t.Cleanup(func() { q.hc(t, "machine", "rename", "renamed", "mini") })
	q.machine(t, "mini")
	if _, err := local.Start(t.Context(), idle); err == nil {
		t.Fatal("alias reassignment accepted stale start")
	}
	project(false, "remove", "--on", "mini", root)
	if list := project(true, "list", "--on", "renamed"); !strings.Contains(list, root) || !strings.Contains(list, idle.MachineID) {
		t.Fatalf("registration did not follow stable ID: %s", list)
	}
	renamed := machineRow(t, local, "renamed", "unused", "Not started")
	if renamed.MachineID != idle.MachineID {
		t.Fatalf("registration moved to another machine: %+v", renamed)
	}
	original := root + ".old"
	if err := os.Rename(root, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, root); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Start(t.Context(), renamed); err == nil || !strings.Contains(err.Error(), "now resolves") {
		t.Fatalf("did not reject redirected project: %v", err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, root); err != nil {
		t.Fatal(err)
	}
	project(true, "remove", "--on", "renamed")
	if _, err := local.Start(t.Context(), renamed); err == nil {
		t.Fatal("accepted start after unregistering project")
	}
	rows, err := local.List(t.Context())
	if err != nil || slices.ContainsFunc(rows, func(r runner.Row) bool { return r.Registered || r.Root == root }) {
		t.Fatalf("removed project still visible: %+v, %v", rows, err)
	}
	qaTrace(t, root, "done")
}
