package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
	"mvdan.cc/sh/v3/interp"
)

func TestNativeTasks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HCR_NATIVE_VALUE", "from caller")
	file := `version: '3'
tasks:
  build:
    cmds: ['echo "$HCR_NATIVE_VALUE" > result']
  down:
    deps: [build]
    cmds: ['echo {{.CLI_ARGS}} >> result']
  status:
    status: ['test -s result']
    cmds: ['exit 1']
  failure: {cmd: 'exit 7'}
  guarded:
    prompt: 'Proceed?'
    cmd: 'touch approved'
  database:
    aliases: [db]
    ready: {started: true}
    cmds: ['touch unexpected']
  migrate: {deps: [db], cmd: 'touch unexpected'}
  backend: {deps: [migrate], cmd: 'touch unexpected'}
  stack:
    cmds:
      - touch unexpected
      - task: backend
  dynamic: {deps: ['{{.SERVICE}}'], cmd: 'touch unexpected'}
`
	if err := os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run := func(args ...string) error {
		t.Helper()
		return runCLI(ctx, append([]string{"-d", dir}, args...), func() (core.Client, error) {
			t.Fatal("foreground execution requested Core")
			return core.Client{}, nil
		}, "")
	}
	if err := run("run", "down", "--", "two words"); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(filepath.Join(dir, "result")); err != nil || string(text) != "from caller\ntwo words\n" {
		t.Fatalf("local dependency and arguments: %q, %v", text, err)
	}
	if err := run("--dry", "run", "down", "--", "unexpected"); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(filepath.Join(dir, "result")); err != nil || string(text) != "from caller\ntwo words\n" {
		t.Fatalf("explicit dry run executed down: %q, %v", text, err)
	}
	if err := run("guarded", "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "approved")); err != nil {
		t.Fatal(err)
	}
	if err := run("--status", "status"); err != nil {
		t.Fatal(err)
	}
	if err := run("--exit-code", "failure"); !errors.Is(err, interp.ExitStatus(7)) {
		t.Fatalf("exit status: %v", err)
	}
	if err := run("--dry", "backend"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"database"}, {"backend"}, {"stack"}, {"backend", "--watch"}, {"dynamic", "SERVICE=db"}} {
		err := run(args...)
		if err == nil || !strings.Contains(err.Error(), "database") || !strings.Contains(err.Error(), "hcr "+args[0]+" --detach") {
			t.Fatalf("%v: missing managed execution hint: %v", args, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "unexpected")); !os.IsNotExist(err) {
		t.Fatalf("readiness graph ran locally: %v", err)
	}
}

func TestInvalidHistoryScopeDoesNotReachCore(t *testing.T) {
	for _, args := range [][]string{
		{"clean-history", "--all", "build"},
		{"clean-history", "build", "deploy"},
		{"clean-history", ""},
		{"clean-history", "--", "build"},
		{"clean-history", "--detach"},
		{"down", "--all"},
	} {
		err := runCLI(t.Context(), args, func() (core.Client, error) {
			t.Fatalf("unsafe scope %q reached Core", args)
			return core.Client{}, nil
		}, "")
		if err == nil || !strings.Contains(err.Error(), "clean-history") {
			t.Fatalf("%q: %v", args, err)
		}
	}
}

func TestGlobalCommandsRejectProjectScope(t *testing.T) {
	for _, tc := range []struct {
		command string
		hint    string
	}{
		{"kill-all --dir=. --yes", "hcr down -d DIR"},
		{"-d . kill-all --clean -y", "hcr down -d DIR"},
		{"clean-history --all -d . -y", "hcr clean-history -d DIR"},
		{"--dir=. clean-history --all", "hcr clean-history -d DIR"},
	} {
		err := runCLI(t.Context(), strings.Fields(tc.command), func() (core.Client, error) {
			t.Fatalf("%s reached Core", tc.command)
			return core.Client{}, nil
		}, "")
		if err == nil || !strings.Contains(err.Error(), tc.hint) {
			t.Errorf("%s: expected guidance %q, got %v", tc.command, tc.hint, err)
		}
	}
}

func TestCleanFlagRequiresKillAll(t *testing.T) {
	for _, action := range []string{"down", "clean-history"} {
		err := runCLI(t.Context(), []string{action, "--clean"}, func() (core.Client, error) {
			t.Fatalf("invalid %s --clean reached Core", action)
			return core.Client{}, nil
		}, "")
		if err == nil || !strings.Contains(err.Error(), "kill-all") {
			t.Fatal(err)
		}
	}
}

func TestDetachedInvocation(t *testing.T) {
	o, err := parse([]string{"backend", "--detach", "-d", "/tmp/project with spaces", "NAME=test", "--", "--flag", "two words"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !o.detach || o.inv.Dir != "/tmp/project with spaces" || !slices.Equal(o.inv.Args, []string{"backend", "NAME=test"}) || !slices.Equal(o.inv.Extra, []string{"--flag", "two words"}) {
		t.Fatal(o)
	}
}

func TestInvalidManagedFlagsDoNotReachCore(t *testing.T) {
	for _, args := range [][]string{
		{"--status", "build", "--detach"},
		{"--detach", "--status", "build"},
		{"--on", "desktop", "build", "--detach", "--status"},
		{"down", "--detach"}, {"--watch", "down"}, {"down", "--force"},
		{"down", "--parallel"}, {"down", "--on", "desktop"}, {"down", "--status"},
		{"down", "extra"}, {"down", "--", "--on", "desktop"}, {"down", "--"},
		{"down", "X=1"}, {"down", "--taskfile", "other.yml"},
	} {
		err := runCLI(t.Context(), args, func() (core.Client, error) {
			t.Fatalf("%v reached Core", args)
			return core.Client{}, nil
		}, "")
		want := "--status cannot be combined with --detach"
		if slices.Contains(args, "down") {
			want = "down"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"down"}, {"-d", ".", "down"}, {"down", "--dir=."}, {"run", "down", "--detach", "--", "arg"}} {
		if _, err := parse(args, io.Discard); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestForegroundWatch(t *testing.T) {
	for _, argv := range [][]string{{"build", "--watch"}, {"auto"}} {
		t.Run(argv[0], func(t *testing.T) {
			dir := t.TempDir()
			qaFile(t, dir, "Taskfile.yml", `version: '3'
tasks:
  build: {sources: [input], cmd: 'cat input > output'}
  auto: {watch: true, sources: [input], cmd: 'cat input > output'}
`)
			qaFile(t, dir, "input", "first")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			done := make(chan struct{})
			var runErr error
			go func() {
				defer close(done)
				runErr = runCLI(ctx, append([]string{"-d", dir}, argv...), func() (core.Client, error) {
					return core.Client{}, errors.New("foreground watcher requested Core")
				}, "")
			}()
			defer func() {
				cancel()
				<-done
			}()
			for _, want := range []string{"first", "second"} {
				for {
					data, _ := os.ReadFile(filepath.Join(dir, "output"))
					if string(data) == want {
						break
					}
					if ctx.Err() != nil {
						t.Fatalf("watch output %q, want %q", data, want)
					}
					if want == "second" {
						qaFile(t, dir, "input", want)
					}
					select {
					case <-done:
						t.Fatalf("watch exited early: %v", runErr)
					case <-time.After(150 * time.Millisecond):
					}
				}
			}
		})
	}
}
