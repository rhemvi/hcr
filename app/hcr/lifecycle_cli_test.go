package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestConfirmationScope(t *testing.T) {
	t.Setenv("TASK_ASSUME_YES", "1")
	root := t.TempDir()
	socket := filepath.Join(root, "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	defer func() { listener.Close(); <-done }()
	go func() {
		defer close(done)
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			var req struct{ Method string }
			if err := json.NewDecoder(c).Decode(&req); err != nil || req.Method != "terminal.list" {
				t.Errorf("unexpected request: %s (%v)", req.Method, err)
			}
			_, _ = io.WriteString(c, `{"jsonrpc":"2.0","id":1,"result":{"terminals":[]}}`+"\n")
			c.Close()
		}
	}()
	s := runner.New(project.Project{Root: root}, core.Client{Socket: socket}, "")
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := w.WriteString("yes\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	for _, tc := range []struct {
		command string
		want    string
	}{
		{"clean-history", "--yes"},
		{"clean-history --all", "--yes"},
		{"kill-all --clean", "--yes"},
		{"-y clean-history --yes=false", "--yes"},
		{"clean-history --all --yes=false", "--yes"},
		{"clean-history build", "No finished history"},
		{"clean-history -y", "No finished history"},
		{"--yes clean-history --all", "No finished history"},
		{"kill-all", "Nothing to stop"},
		{"kill-all --clean -y", "No finished history"},
	} {
		o, err := parse(strings.Fields(tc.command), io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err = lifecycle(t.Context(), s, o, in, &out)
		if tc.want == "--yes" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: expected refusal, got %q, %v", tc.command, out.String(), err)
			}
		} else if err != nil || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "[y/N]") {
			t.Errorf("%s: %q, %v", tc.command, out.String(), err)
		}
	}
	if data, err := io.ReadAll(in); err != nil || string(data) != "yes\n" {
		t.Fatalf("consumed piped input: %q, %v", data, err)
	}
}

func TestInteractiveConfirmation(t *testing.T) {
	for _, tc := range []struct {
		input string
		yes   bool
	}{
		{" YES \n", true}, {"y\n", true}, {"\n", false}, {"no\n", false}, {"\x04", false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			master, tty, err := pty.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer master.Close()
			defer tty.Close()
			if _, err := master.WriteString(tc.input); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var out strings.Builder
			ok, err := confirmAction(ctx, tty, &out, "Clear history?")
			if tc.input == "\x04" {
				if ok || err == nil || !strings.Contains(err.Error(), "--yes") {
					t.Fatalf("EOF: %v, %v", ok, err)
				}
			} else if err != nil || ok != tc.yes || strings.Contains(out.String(), "Cancelled.") == tc.yes {
				t.Fatalf("%q: %v, %v", out.String(), ok, err)
			}
		})
	}
}

func TestCommandFlagPlacement(t *testing.T) {
	t.Chdir(t.TempDir())
	qaFile(t, ".", "Taskfile.yml", "version: '3'\ntasks:\n  logs: {cmd: 'touch unexpected'}\n")
	stop := errors.New("Core unavailable")
	for _, command := range []string{
		"--on mini doctor", "doctor --on mini", "--on mini project ls -y", "project add --on mini --yes",
		"-yj ls", "ls --json --yes", "--tail 2 -fy logs api", "logs api --yes --follow", "-y down", "kill api --yes",
		"-y restart api", "--on mini -y restart api", "-y attach api", "--clean -y kill-all", "--all --yes clean-history",
		"restart --color=false api", "--on mini restart -c api", "-d . clean-history build", "down -d .", "kill -d . api", "attach -d . api",
	} {
		err := runCLI(t.Context(), strings.Fields(command), func() (core.Client, error) { return core.Client{}, stop }, "")
		if !errors.Is(err, stop) {
			t.Errorf("%s: %v", command, err)
		}
	}
	if _, err := os.Stat("unexpected"); !os.IsNotExist(err) {
		t.Fatalf("executed a shadowed task: %v", err)
	}
}
