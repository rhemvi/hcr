package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestDiscoverProjectWithoutExecution(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	qaFile(t, dir, "Taskfile.yml", `version: '3'
vars:
  SECRET: {sh: 'touch shell-ran'}
tasks:
  public:
    desc: '{{.SECRET}}'
    cmds: ['touch task-ran']
  hidden:
    internal: true
    cmds: ['exit 1']
`)
	var output bytes.Buffer
	if err := receiveDiscovery(t.Context(), nil, &output); err != nil {
		t.Fatal(err)
	}
	var d runner.Discovery
	if err := json.Unmarshal(output.Bytes(), &d); err != nil || d.Root != dir || len(d.Tasks) != 1 || d.Tasks[0].Name != "public" {
		t.Fatalf("unexpected discovery %s: %v", output.String(), err)
	}
	for _, name := range []string{"shell-ran", "task-ran"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("discovery ran %s: %v", name, err)
		}
	}
	if err := receiveDiscovery(t.Context(), []string{"--on", "other"}, io.Discard); err == nil {
		t.Fatal("discovery accepted redirection")
	}
}

func TestProjectSyntaxBeforeConnect(t *testing.T) {
	connect := func() (core.Client, error) {
		t.Fatal("invalid project command tried to connect")
		return core.Client{}, nil
	}
	for _, args := range [][]string{
		nil, {"register"}, {"add", "/tmp"}, {"add", "--on", "mini", "--on", "other"},
		{"add", "--on", "mini", "a", "b"}, {"list", "/tmp"}, {"ls", "--on", ""},
		{"remove"}, {"remove", "--on", "mini", ""}, {"remove", "--on", "mini", "--all"},
		{"remove", "--on", "mini", "--"}, {"--on", "mini", "--", "remove"},
	} {
		if err := projectCLI(t.Context(), args, connect, io.Discard); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
