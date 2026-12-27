package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestLogsFlags(t *testing.T) {
	connect := func() (core.Client, error) {
		t.Fatal("connected to Core for help or invalid arguments")
		return core.Client{}, nil
	}
	for _, args := range [][]string{nil, {""}, {"a", "b"}, {"a", "--tail=-1"}, {"--tail", "many", "a"}, {"a", "--on", "host"}, {"a", "--detach"}} {
		if err := logsCLI(t.Context(), args, connect, io.Discard); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	var help strings.Builder
	if err := logsCLI(t.Context(), []string{"-h"}, connect, &help); err != nil || !strings.Contains(help.String(), "--follow") {
		t.Fatalf("help: %q, %v", help.String(), err)
	}
}

type logSink func(string) error

func (f logSink) Write(data []byte) (int, error) {
	return len(data), f(string(data))
}

func TestQALogs(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	q := startQACore(t, qaBinary(t))
	connect := func() (core.Client, error) { return q.client, nil }
	local := q.project(t, `  report:
    cmds: ['seq 1 300', 'echo last']
  idle: {cmds: ['echo unused']}
`)
	q.wait(t, qaLaunch(t, local, "report"), true)
	row := qaRow(t, local, "report", "Completed")
	if got := q.cli(t, local, "logs", "report"); !strings.HasPrefix(got, "1\n2\n") || strings.Count(got, "\n") != 301 || !strings.HasSuffix(got, "300\nlast\n") {
		t.Fatalf("incomplete task history: %q", got)
	}
	if got := q.cli(t, local, "logs", row.Address, "--tail", "3", "-f"); got != "299\n300\nlast\n" {
		t.Fatalf("finished tail across commands: %q", got)
	}
	if got := q.cli(t, local, "logs", "--tail=0", "report"); got != "" {
		t.Fatalf("empty tail: %q", got)
	}
	for _, id := range []string{"idle", "missing"} {
		if err := logsCLI(t.Context(), []string{id, "-d", local.Root()}, connect, io.Discard); err == nil {
			t.Errorf("accepted task without logs: %s", id)
		}
	}
	failure := errors.New("closed pipe")
	if err := logsCLI(t.Context(), []string{"-d", local.Root(), "report"}, connect, logSink(func(string) error { return failure })); !errors.Is(err, failure) {
		t.Fatalf("lost writer error: %v", err)
	}
	t.Run("follow", func(t *testing.T) {
		s := q.project(t, `  worker:
    cmds:
      - 'echo first; while ! test -e next; do sleep 0.02; done; seq 1 300'
      - 'echo second; while ! test -e finish; do sleep 0.02; done; echo final'
`)
		address := qaLaunch(t, s, "worker")
		machineRow(t, s, "", "worker", "Running")
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		var got strings.Builder
		err := logsCLI(ctx, []string{"worker", "-d", s.Root(), "-f"}, connect, logSink(func(text string) error {
			got.WriteString(text)
			switch text {
			case "first":
				qaFile(t, s.Root(), "next", "")
			case "second":
				qaFile(t, s.Root(), "finish", "")
			}
			return nil
		}))
		if err != nil || !strings.HasPrefix(got.String(), "first\n1\n") || !strings.HasSuffix(got.String(), "300\nsecond\nfinal\n") || strings.Count(got.String(), "\n") != 303 {
			t.Fatalf("follow: %q, %v", got.String(), err)
		}
		q.wait(t, address, true)
	})
	t.Run("registered-remote", func(t *testing.T) {
		other := q.machine(t, "lab")
		remote := other.project(t, `  report:
    cmds: ['echo remote-one', 'echo remote-two']
  live:
    cmds: ['echo old; echo remote-live; while ! test -e release; do sleep 0.02; done; echo remote-end; sleep 60']
    ready: {log: 'remote-live', interval: 30ms, timeout: 3s}
`)
		q.cli(t, local, "project", "add", "--on", "lab", remote.Root())
		other.wait(t, qaLaunch(t, remote, "report"), true)
		finished := machineRow(t, local, "lab", "report", "Completed")
		if got := q.cli(t, local, "logs", finished.Address, "--follow"); got != "remote-one\nremote-two\n" {
			t.Fatalf("remote history: %q", got)
		}
		other.wait(t, qaLaunch(t, remote, "live"), true)
		active := machineRow(t, local, "lab", "live", "Ready")
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		var got strings.Builder
		err := logsCLI(ctx, []string{"-f", active.Address, "--tail", "1", "-d", local.Root()}, connect, logSink(func(text string) error {
			got.WriteString(text)
			switch text {
			case "remote-live":
				qaFile(t, remote.Root(), "release", "")
			case "remote-end":
				cancel()
			}
			return nil
		}))
		if !errors.Is(err, context.Canceled) || got.String() != "remote-live\nremote-end\n" {
			t.Fatalf("cancel: %q, %v", got.String(), err)
		}
		qaRow(t, remote, "live", "Ready")
	})
}
