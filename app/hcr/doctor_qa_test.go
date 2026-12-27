package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQADoctor(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	q := startQACore(t, qaBinary(t))
	dir := t.TempDir()
	out := q.remoteCommand(t, dir, true, "doctor")
	for _, want := range []string{"HCR: ", q.client.Socket, "Herdr Core: connected", "Taskfile: not found", "none registered"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in %s", want, out)
		}
	}
	remote := q.machine(t, "mini")
	qaFile(t, filepath.Dir(remote.client.Socket), "Taskfile.yml", "not valid: [")
	qaFile(t, dir, "Taskfile.yml", "version: '3'\ntasks:\n  doctor: {cmds: ['touch ran']}\n")
	bin := t.TempDir()
	for _, name := range []string{"hc", "herdr-core", "sh"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	q.machineWithPath(t, "bare", bin)
	out = q.remoteCommand(t, dir, false, "doctor")
	for _, want := range []string{"Taskfile: valid", "mini: connected", "compatible, Core connected", "bare: connected", "PATH"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in %s", want, out)
		}
	}
	out = q.remoteCommand(t, dir, true, "doctor", "--on", "mini")
	if !strings.Contains(out, "compatible, Core connected") || strings.Contains(out, "bare") {
		t.Fatalf("wrong machine scope: %s", out)
	}
	out = q.remoteCommand(t, dir, false, "doctor", "--on=missing")
	if !strings.Contains(out, "unknown Core machine") || !strings.Contains(out, "hc machine ls") {
		t.Fatalf("unknown machine: %s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
		t.Fatalf("doctor launched a task: %v", err)
	}
	qaFile(t, dir, "Taskfile.yml", "version: '3'\ntasks: [")
	out = q.remoteCommand(t, dir, false, "doctor", "--on=mini")
	if !strings.Contains(out, "Taskfile: invalid") || !strings.Contains(out, "compatible, Core connected") {
		t.Fatalf("invalid Taskfile hid machine diagnostics: %s", out)
	}
}
