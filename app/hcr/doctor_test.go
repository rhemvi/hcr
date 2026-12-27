package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestDoctorRejectsExtraArgumentsBeforeConnecting(t *testing.T) {
	connect := func() (core.Client, error) {
		t.Fatal("unexpected connection attempt")
		return core.Client{}, nil
	}
	for _, args := range [][]string{{"--on"}, {"--on="}, {"--on", " "}, {"--on", "--detach"}, {"--on=a", "--on=b"}, {"--"}, {"task"}} {
		if err := doctorCLI(t.Context(), args, connect, io.Discard); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("doctor %v: %v", args, err)
		}
	}
	if err := receiveDoctor(t.Context(), []string{"task"}, io.Discard); err == nil {
		t.Fatal("handshake accepted a task")
	}
}

func TestDoctorLocalValidation(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	qaFile(t, dir, "Taskfile.yml", `version: '3'
vars:
  SECRET: {sh: 'touch ran'}
dotenv: ['.env']
tasks:
  doctor:
    status: ['touch ran']
    cmds: ['touch ran']
`)
	qaFile(t, dir, ".env", "VAR=ok\n")
	client := core.Client{Socket: filepath.Join(dir, "missing.sock")}
	var out strings.Builder
	err := doctorCLI(t.Context(), nil, func() (core.Client, error) { return client, nil }, &out)
	if err == nil || !strings.Contains(err.Error(), "hc server start") || !strings.Contains(out.String(), client.Socket) || !strings.Contains(out.String(), "Taskfile: valid") {
		t.Fatalf("missing Core: %s (%v)", out.String(), err)
	}
	if _, err := os.Stat("ran"); !os.IsNotExist(err) {
		t.Fatalf("doctor executed a Taskfile expression: %v", err)
	}
	qaFile(t, dir, "Taskfile.yml", "version: '3'\nincludes: {missing: ./absent.yml}\n")
	if _, err := doctorTaskfile(); err == nil {
		t.Fatal("missing required include was treated as an optional root Taskfile")
	}
	t.Chdir(t.TempDir())
	if file, err := doctorTaskfile(); err != nil || file != "" {
		t.Fatalf("outside a project: %q, %v", file, err)
	}
}

func TestDoctorOfflineMachine(t *testing.T) {
	var out strings.Builder
	machines := []core.Machine{{Name: "work", State: "unreachable"}}
	err := doctorMachines(t.Context(), core.Client{}, machines, "", &out)
	if err == nil || !strings.Contains(out.String(), "work: unreachable") || !strings.Contains(out.String(), "hc machine ls") {
		t.Fatalf("offline machine: %s (%v)", out.String(), err)
	}
}
