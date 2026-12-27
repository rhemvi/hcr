package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

func TestQARegisteredDashboard(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	q := startQACore(t, qaBinary(t))
	peer := q.machine(t, "mini")
	local := q.project(t, "  report: {cmd: 'touch wrong-machine'}\n")
	remote := peer.project(t, `  report:
    desc: Build metrics
    silent: true
    cmds: ['echo marker-one; echo marker-two; echo made >> trace']
  unused: {cmd: 'exit 1'}
`)
	q.cli(t, local, "project", "add", "--on", "mini", remote.Root())
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, q.binary)
	cmd.Dir = local.Root()
	cmd.Env = append(q.env, "TERM=xterm-256color")
	screen := newLiveScreen()
	defer screen.close()
	if err := screen.Resize(110, 32); err != nil {
		t.Fatal(err)
	}
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 110, Rows: 32})
	if err != nil {
		t.Fatal(err)
	}
	drained := make(chan struct{})
	go func() { defer close(drained); _, _ = io.Copy(screen, terminal) }()
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
		terminal.Close()
		<-drained
	}()
	send := func(text string) {
		t.Helper()
		if _, err := terminal.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(tokens ...string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case <-screen.dirty:
				text := ansi.Strip(screen.snapshot())
				ok := true
				for _, token := range tokens {
					if !strings.Contains(text, token) {
						ok = false
						break
					}
				}
				if ok {
					return
				}
			case <-timeout:
				t.Fatalf("waiting for %q:\n%s", tokens, ansi.Strip(screen.snapshot()))
			}
		}
	}
	wait("mini ·", "Build metrics", "unused")
	send("mmini\r")
	wait("machine: mini", "Build metrics")
	send("/metrics\r")
	wait("/metrics", "1 / 1", "s start")
	send("s")
	wait("Completed", "mini/t", "duration")
	send("\r")
	wait("marker-one", "marker-two")
	send("/marker\r")
	wait("1/2")
	send("n")
	wait("2/2")
	send("N")
	wait("1/2")
	send("\r")
	wait("Completed", "s start")
	send("q")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	qaTrace(t, remote.Root(), "made")
	if _, err := os.Stat(local.Root() + "/wrong-machine"); !os.IsNotExist(err) {
		t.Fatalf("local namesake executed: %v", err)
	}
}
