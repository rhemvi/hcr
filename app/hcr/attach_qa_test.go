package main

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

func (q qaCore) dashboardAttach(t *testing.T) {
	q.attachRoundTrip(t, q)
}

func (q qaCore) attachRoundTrip(t *testing.T, owner qaCore) {
	measured, meter := q.metered(t)
	first, receivedFirst, resumeFirst := qaGate(t)
	second, receivedSecond, resumeSecond := qaGate(t)
	end, finished, finish := qaGate(t)
	s := owner.project(t, `  interactive:
    silent: true
    cmds:
      - |
        printf '\033[35mwaiting\033[0m\n'
        for gate in `+first+" "+second+`; do
          read -r answer || exit 1
          echo "received-$answer"
          curl --noproxy "*" -fsS "$gate"
          printf '\033[35mfresh-%s\033[0m\n' "$answer"
        done
        curl --noproxy "*" -fsS `+end+`
`)
	run := qaLaunch(t, s, "interactive")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, q.binary)
	cmd.Dir = s.Root()
	if owner.client != q.client {
		cmd.Dir = t.TempDir()
	}
	cmd.Env = append(q.env, "TERM=xterm-256color", "HC_SOCKET="+measured.client.Socket)
	screen := newLiveScreen()
	defer screen.close()
	if err := screen.Resize(110, 30); err != nil {
		t.Fatal(err)
	}
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 110, Rows: 30})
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
	send := func(keys string) {
		t.Helper()
		if _, err := terminal.WriteString(keys); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(marker string, live, colored bool) {
		t.Helper()
		timeout := time.After(4 * time.Second)
		for {
			select {
			case <-screen.dirty:
				frame := screen.snapshot()
				plain := ansi.Strip(frame)
				magenta := strings.Contains(frame, "\x1b[35m"+marker) || strings.Contains(frame, "\x1b[38;5;5m"+marker)
				if strings.Contains(plain, marker) && strings.Contains(plain, "● LIVE") == live && (!colored || magenta) {
					return
				}
			case <-timeout:
				t.Fatalf("waiting for %q (live=%v, colored=%v), got %q", marker, live, colored, screen.snapshot())
			}
		}
	}
	wait("a attach", false, false)
	send("\r")
	wait("waiting", true, true)
	meter.counts()
	for i, gate := range []struct {
		answer           string
		received, resume func()
	}{{"one", receivedFirst, resumeFirst}, {"two", receivedSecond, resumeSecond}} {
		send("a")
		wait("waiting", false, false)
		send(gate.answer + "\r")
		gate.received()
		wait("received-"+gate.answer, false, false)
		send("\x1d")
		wait("received-"+gate.answer, true, false)
		gate.resume()
		wait("fresh-"+gate.answer, true, true)
		if got := meter.counts(); got["hello"] != 2 || got["terminal.read"] != 0 {
			t.Fatalf("cycle %d: unexpected attach or read count: %v", i+1, got)
		}
	}
	finished()
	send("q")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	finish()
	owner.wait(t, run, true)
}
