package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-task/task/v3/cli"
	taskerrors "github.com/go-task/task/v3/errors"
)

func TestListFormatting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("TASK_SILENT", "false")
	t.Setenv("TASK_COLOR_GREEN", "32")
	if err := os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte(`version: '3'
tasks:
  a:build: {desc: Build, cmd: build}
  start: {desc: Start, cmd: serve}
`), 0600); err != nil {
		t.Fatal(err)
	}
	list := func(colored bool, first string, flags ...string) {
		t.Helper()
		var out bytes.Buffer
		args := append([]string{"--list", "--dir", dir}, flags...)
		if err := cli.Run(t.Context(), args, cli.Options{Stdout: &out}); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if strings.Contains(text, "\x1b[32mstart") != colored || !colored && strings.Contains(text, "\x1b[") {
			t.Fatalf("unexpected colors: %q", text)
		}
		if lines := strings.Split(text, "\n"); len(lines) < 3 || !strings.Contains(lines[1], first) {
			t.Fatalf("unexpected order: %q", text)
		}
	}
	t.Setenv("TASK_COLOR", "")
	list(false, "start")
	list(false, "start", "--color=true")
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("CI", "")
	if err := os.WriteFile(filepath.Join(dir, ".taskrc.yml"), []byte("color: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	list(true, "start", "--sort=default")
	t.Setenv("TASK_COLOR", "false")
	list(false, "a:build", "--sort=none")
	list(true, "start", "--color=true")
	list(false, "start")
}

func TestValidateLocalTargets(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NO_COLOR", "")
	file := `version: '3'
vars: {DYNAMIC: {sh: 'touch marker'}}
tasks:
  build:
    desc: 'Build {{.NAME}} {{.DYNAMIC}}'
    aliases: [compile]
    cmds: ['touch marker']
  'serve:*': {cmd: 'touch marker'}
  hidden: {internal: true, desc: Hidden, cmd: hidden}
`
	check := func(content string, args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		opts := cli.Options{Stdin: strings.NewReader(content), Stdout: &out, Stderr: &out}
		in, err := cli.Parse(append([]string{"-d", dir, "-t", "-", "--color=true"}, args...), opts)
		if err != nil {
			t.Fatal(err)
		}
		err = in.ValidateLocalTargets(t.Context(), opts)
		return out.String(), err
	}
	text, err := check(file, "compile", "serve:api", "NAME=api", "list")
	missing, ok := errors.AsType[*taskerrors.TaskNotFoundError](err)
	if !ok || missing.TaskName != "list" || !strings.Contains(text, "\x1b[32mbuild") || !strings.Contains(text, "Build api") || strings.Contains(text, "hidden") {
		t.Fatalf("diagnostic: %q, %v", text, err)
	}
	if text, err := check(file, "compile", "serve:api", "--", "list"); err != nil || text != "" {
		t.Fatalf("unexpected diagnostic: %q, %v", text, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); !os.IsNotExist(err) {
		t.Fatal("target validation executed a shell expression")
	}
	remote := "version: '3'\nincludes:\n  lib: {taskfile: 'https://example.invalid/Taskfile.yml', optional: true}\n"
	if text, err := check(remote, "lib:build"); err != nil || text != "" {
		t.Fatalf("validated an incomplete remote graph: %q, %v", text, err)
	}
}

func TestSafeInspection(t *testing.T) {
	dir := t.TempDir()
	file := `version: '3'
dotenv: [.env]
vars: {DYNAMIC: {sh: 'touch marker'}}
tasks:
  dev:
    desc: 'Start {{.DYNAMIC}}'
    status: ['touch marker']
    cmds: ['touch marker']
`
	if err := os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--list", "--json"}, {"--dry", "dev"}, {"--summary", "dev"}, {"__complete", ""}} {
		var out bytes.Buffer
		opts := cli.Options{Stdout: &out, Stderr: &out, SafeInspection: true}
		argv := append([]string{args[0], "--dir", dir}, args[1:]...)
		if err := cli.Run(t.Context(), argv, opts); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "dev") || args[0] == "--list" && !json.Valid(out.Bytes()) {
			t.Fatalf("%v: %q", args, out.String())
		}
		if _, err := os.Stat(filepath.Join(dir, "marker")); !os.IsNotExist(err) {
			t.Fatalf("%v executed a shell expression", args)
		}
	}
}
