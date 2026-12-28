package project

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-task/task/v3"
	taskcli "github.com/go-task/task/v3/cli"
)

func loadProject(t *testing.T, root string, args ...string) Project {
	t.Helper()
	in, err := taskcli.Parse(append([]string{"-d", root}, args...), taskcli.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Current(in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDiscoverWithoutRunningShell(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project with spaces")
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	file := `version: '3'
vars:
  SIDE_EFFECT:
    sh: touch unexpected
tasks:
  go:run:
    desc: Run backend
    cmds: ['echo {{.SIDE_EFFECT}}']
  hidden:
    internal: true
    cmds: [echo internal]
`
	if err := os.WriteFile(filepath.Join(root, "Taskfile.yml"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	p := loadProject(t, root)
	if err := p.Discover(); err != nil {
		t.Fatal(err)
	}
	if len(p.Tasks) != 1 || p.Tasks[0].Name != "go:run" || p.Tasks[0].Description != "Run backend" {
		t.Fatal(p.Tasks)
	}
	if _, err := os.Stat(filepath.Join(root, "unexpected")); !os.IsNotExist(err) {
		t.Fatal("ran dynamic variable during discovery")
	}
	q := loadProject(t, filepath.Join(root, "empty"))
	if err := q.Discover(); err != nil || len(q.Tasks) != 0 {
		t.Fatal("inherited ancestor", q.Tasks, err)
	}
}

type capture struct{ commands []task.Command }

func (c *capture) State(string, string, string) {}
func (c *capture) Execute(_ context.Context, cmd task.Command) error {
	c.commands = append(c.commands, cmd)
	return nil
}

func TestInvocation(t *testing.T) {
	root := t.TempDir()
	file := `version: '3'
tasks:
  dev:
    dir: api
    cmds: ['echo {{.GREETING}} {{.CLI_ARGS}}', 'echo done']
`
	if err := os.WriteFile(filepath.Join(root, "Taskfile.yaml"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	p := loadProject(t, root, "dev", "GREETING=hello", "--", "one two")
	c := new(capture)
	if err := RunManaged(t.Context(), &p.Invocation, taskcli.Options{Engine: c}); err != nil {
		t.Fatal(err)
	}
	if len(c.commands) != 2 || !strings.Contains(c.commands[0].Script, "hello 'one two'") || c.commands[0].Dir != filepath.Join(root, "api") || c.commands[1].Script != "echo done" {
		t.Fatal(c.commands)
	}
}

func TestManagedWatch(t *testing.T) {
	root := t.TempDir()
	file := `version: '3'
tasks:
  default: {watch: true, aliases: [auto], cmd: 'echo watching'}
  'watch:*': {watch: true, cmd: 'echo wildcard'}
  build: {cmd: 'echo building'}
`
	if err := os.WriteFile(filepath.Join(root, "Taskfile.yml"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{{"build", "-w"}, {"auto"}, {"watch:src"}, {"build", "default"}, {"X=1"}} {
		p := loadProject(t, root, argv...)
		if target, err := p.ValidateTargets(t.Context(), &p.Invocation); err != nil || !target.WatchIgnored {
			t.Fatalf("preflight %v: %v", argv, err)
		}
		c := new(capture)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		err := RunManaged(ctx, &p.Invocation, taskcli.Options{Engine: c})
		cancel()
		want := 1
		if argv[0] == "build" && argv[1] == "default" {
			want = 2
		}
		if err != nil || len(c.commands) != want {
			t.Fatalf("execution %v: %v, commands %v", argv, err, c.commands)
		}
	}
}
