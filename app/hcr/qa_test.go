package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
)

func qaFile(t testing.TB, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func qaTrace(t *testing.T, dir string, want ...string) {
	t.Helper()
	trace, err := os.ReadFile(filepath.Join(dir, "trace"))
	if err != nil || !slices.Equal(strings.Fields(string(trace)), want) {
		t.Fatalf("execution order %q, want %v: %v", trace, want, err)
	}
}

func TestQAChecksumGraph(t *testing.T) {
	dir := t.TempDir()
	qaFile(t, dir, "Taskfile.yml", `version: '3'
tasks:
  build:
    sources: [input]
    generates: [output]
    cmds: ['echo build >> trace', 'cp input output', 'test ! -f fail']
  package:
    deps: [build]
    sources: [output]
    generates: [archive]
    cmds: ['echo package >> trace', 'cp output archive']
`)
	run := func(wantSuccess bool, flags ...string) {
		t.Helper()
		err := runCLI(t.Context(), append([]string{"-d", dir, "package"}, flags...), coreClient, "")
		if (err == nil) != wantSuccess {
			t.Fatalf("package %v: expected success=%v, got %v", flags, wantSuccess, err)
		}
	}
	qaFile(t, dir, "input", "v1")
	run(true, "--dry")
	run(true)
	run(true)
	qaTrace(t, dir, "build", "package")
	if err := os.Remove(filepath.Join(dir, "archive")); err != nil {
		t.Fatal(err)
	}
	run(true)
	qaTrace(t, dir, "build", "package", "package")
	qaFile(t, dir, "input", "v2")
	qaFile(t, dir, "fail", "")
	run(false)
	qaTrace(t, dir, "build", "package", "package", "build")
	if err := os.Remove(filepath.Join(dir, "fail")); err != nil {
		t.Fatal(err)
	}
	run(true)
	run(true, "--force")
	qaTrace(t, dir, "build", "package", "package", "build", "build", "package", "build", "package")
	if data, err := os.ReadFile(filepath.Join(dir, "archive")); err != nil || string(data) != "v2" {
		t.Fatalf("packaged stale data: %q, %v", data, err)
	}
}

type qaCore struct {
	client core.Client
	binary string
	env    []string
}

func (q qaCore) hc(t testing.TB, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "hc", args...)
	cmd.Env = q.env
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("hc %v: %v: %s", args, err, out)
	}
	return out
}

func (q qaCore) project(t testing.TB, tasks string) *runner.Service {
	t.Helper()
	dir := t.TempDir()
	qaFile(t, dir, "Taskfile.yml", "version: '3'\ntasks:\n"+tasks)
	return q.inProject(t, dir)
}

func (q qaCore) inProject(t testing.TB, dir string) *runner.Service {
	t.Helper()
	o, err := parse([]string{"-d", dir}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	p, err := project.Current(o.inv)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Discover(); err != nil {
		t.Fatal(err)
	}
	s := runner.New(p, q.client, q.binary)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Down(ctx); err != nil {
			t.Error(err)
		}
	})
	return s
}

func (q qaCore) cli(t *testing.T, s *runner.Service, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), q.binary, args...)
	cmd.Dir, cmd.Env = s.Root(), q.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("hcr %v: %v: %s", args, err, out)
	}
	return string(out)
}

func qaLaunch(t testing.TB, s *runner.Service, args ...string) string {
	t.Helper()
	term, err := s.Launch(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	return term.Address
}

func (q qaCore) wait(t testing.TB, address string, success bool) {
	t.Helper()
	out := q.hc(t, "wait", address, "--timeout", "10", "--json")
	var result struct {
		Ended bool `json:"ended"`
		Code  *int `json:"exit_code"`
	}
	if err := json.Unmarshal(out, &result); err != nil || !result.Ended || result.Code == nil || (*result.Code == 0) != success {
		log, _ := q.client.Read(t.Context(), address)
		t.Fatalf("expected success=%v, got %s: %s", success, out, log)
	}
}

func qaRow(t *testing.T, s *runner.Service, task, status string) runner.Row {
	t.Helper()
	row, err := s.Find(t.Context(), task)
	if err != nil || row.Status != runner.Status(status) {
		t.Fatalf("%s: expected %s, got %+v: %v", task, status, row, err)
	}
	return row
}

func startQACore(t testing.TB, binary string) qaCore {
	t.Helper()
	return startCoreWithPath(t, binary, filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func startCoreWithPath(t testing.TB, binary, path string) qaCore {
	t.Helper()
	home := t.TempDir()
	socket := filepath.Join(home, "qa.sock")
	q := qaCore{
		client: core.Client{Socket: socket}, binary: binary,
		env: []string{"HOME=" + home, "PATH=" + path, "HC_SOCKET=" + socket, "HC_SESSION=" + filepath.Base(home), "XDG_RUNTIME_DIR=" + home, "SHELL=/bin/sh"},
	}
	q.hc(t, "server", "start")
	t.Cleanup(func() { q.hc(t, "server", "stop") })
	if info, err := os.Stat(socket); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("missing private Core socket %s: %v", socket, err)
	}
	return q
}

func qaBinary(t testing.TB) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "hcr")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-tags", "no_remote", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build HCR: %v: %s", err, out)
	}
	return binary
}

func TestQAManaged(t *testing.T) {
	if os.Getenv("HCR_LIVE_QA") != "1" {
		t.Skip("run task go:qa for isolated Herdr Core tests")
	}
	binary := qaBinary(t)
	q := startQACore(t, binary)
	t.Run("execution", q.remoteExecution)
	t.Run("managed-watch", q.managedWatch)
	t.Run("remote-maintenance", q.remoteMaintenance)
	t.Run("remote", q.remoteTasks)
	t.Run("remote-attach", func(t *testing.T) { q.attachRoundTrip(t, q.machine(t, "mini")) })
	t.Run("other-projects", q.otherProjects)
	t.Run("parallel", q.parallel)
	t.Run("failfast", q.failfast)
	t.Run("overlapping-parents", q.overlappingParents)
	t.Run("overlapping-output", q.overlappingOutput)
	t.Run("nested", q.nested)
	t.Run("nested-parents", q.nestedParents)
	t.Run("ignored-errors", q.ignoredErrors)
	t.Run("readiness", q.readiness)
	t.Run("shared-startup", q.sharedStartup)
	t.Run("dashboard-stream", q.dashboardStream)
	t.Run("dashboard-attach", q.dashboardAttach)
	t.Run("event-traffic", q.eventTraffic)
	t.Run("event-exit", q.eventExit)
	t.Run("event-shutdown", q.eventShutdown)
	t.Run("timeout", func(t *testing.T) {
		s := q.project(t, `  service:
    cmds: ['echo started >> trace; sleep 30']
    ready: {log: 'never ready', interval: 30ms, timeout: 1s}
  client: {deps: [service], cmds: ['echo unexpected >> trace']}
`)
		q.wait(t, qaLaunch(t, s, "client"), false)
		qaRow(t, s, "client", "Blocked")
		if qaRow(t, s, "service", "Timed out").Live {
			t.Fatal("timed-out service still running")
		}
		qaTrace(t, s.Root(), "started")
	})
}

func (q qaCore) ignoredErrors(t *testing.T) {
	s := q.project(t, `  cleanup:
    cmds:
      - cmd: exit 13
        ignore_error: true
  deploy: {deps: [cleanup], cmds: ['echo deployed >> trace']}
  silent:
    silent: true
    ignore_error: true
    cmds: ['exit 14']
  continued:
    cmds:
      - cmd: exit 15
        ignore_error: true
      - echo continued >> trace
  failed: {cmds: ['exit 13']}
  blocked: {deps: [failed], cmds: ['echo unexpected >> trace']}
  mixed:
    cmds:
      - cmd: exit 13
        ignore_error: true
        silent: true
      - echo deploying
      - exit 15
`)
	q.wait(t, qaLaunch(t, s, "deploy"), true)
	qaRow(t, s, "deploy", "Completed")
	q.wait(t, qaLaunch(t, s, "silent"), true)
	q.wait(t, qaLaunch(t, s, "continued"), true)
	q.wait(t, qaLaunch(t, s, "blocked"), false)
	qaRow(t, s, "blocked", "Blocked")
	qaTrace(t, s.Root(), "deployed", "continued")
	q.wait(t, qaLaunch(t, s, "mixed"), false)
	mixed := qaRow(t, s, "mixed", "Failed")
	results := s.Read(t.Context(), mixed, nil)
	if len(results) != 3 || !results[0].Ignored || results[0].Detail != "Exit code 13" || results[0].Announcement != "" ||
		results[1].Status != "Completed" || results[1].Ignored || results[2].Ignored || results[2].Detail != "Exit code 15" ||
		mixed.Address != results[2].Address || mixed.Detail != "Exit code 15" {
		t.Fatalf("ignored exit obscured subsequent failure: %+v, %+v", mixed, results)
	}
	for _, tc := range []struct {
		task, result, detail string
		ignored              bool
	}{
		{"cleanup", "Completed", "Exit code 13", true},
		{"silent", "Completed", "Exit code 14", true},
		{"continued", "Completed", "Exit code 15", true},
		{"failed", "Failed", "Exit code 13", false},
	} {
		row := qaRow(t, s, tc.task, tc.result)
		steps := s.Read(t.Context(), row, nil)
		if len(steps) == 0 || steps[0].Status != "Failed" || steps[0].Detail != tc.detail || steps[0].Ignored != tc.ignored {
			t.Fatalf("%s lost its command result: %+v", tc.task, steps)
		}
		if strings.Contains(outputSummary(row), tc.detail) == tc.ignored {
			t.Fatalf("%s incorrect task summary: %s", tc.task, outputSummary(row))
		}
	}
}

func qaGate(t *testing.T) (string, func(), func()) {
	t.Helper()
	started := make(chan struct{}, 2)
	ctx, unblock := context.WithCancel(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
		}
		select {
		case <-ctx.Done():
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		unblock()
		server.Close()
	})
	wait := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("expected command did not reach the gate")
		}
	}
	return server.URL, wait, unblock
}

func (q qaCore) otherProjects(t *testing.T) {
	url, started, release := qaGate(t)
	s := q.project(t, `  install: {status: ['true'], cmds: ['echo unexpected']}
  build: {deps: [install], cmds: ['echo built']}
  serve:
    deps: [build]
    cmds: ['curl --noproxy "*" -fsS `+url+`']
  parent: {cmds: [{task: serve}]}
`)
	run := qaLaunch(t, s, "parent")
	started()
	qaRow(t, s, "install", "Up to date")
	qaRow(t, s, "build", "Completed")
	home := runner.New(project.Project{Root: t.TempDir()}, q.client, q.binary)
	rows, err := home.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != "parent" || !rows[0].Pending || rows[1].ID != "serve" || !rows[1].Live {
		t.Fatalf("expected only waiting parent and running service outside project: %+v", rows)
	}
	release()
	q.wait(t, run, true)
	if rows, err := home.List(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("finished project remained visible: %+v, %v", rows, err)
	}
	qaRow(t, s, "serve", "Completed")
}

func (q qaCore) nested(t *testing.T) {
	for _, tc := range []struct {
		action, result string
	}{
		{"finish", "Completed"},
		{"fail", "Failed"},
		{"kill", "Stopped"},
		{"down", "Stopped"},
		{"child-first", "Stopped"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			url, wait, unblock := qaGate(t)
			before := "      - echo preparing; echo before >> trace\n"
			if tc.action == "child-first" {
				before = ""
			}
			s := q.project(t, `  deploy:
    aliases: [ship]
    cmds:
`+before+`      - task: build
      - echo after >> trace
  build:
    cmds: ['echo child >> trace; curl --noproxy "*" -fsS `+url+`; test ! -f fail']
`)
			if tc.action == "fail" {
				qaFile(t, s.Root(), "fail", "")
			}
			run := qaLaunch(t, s, "ship")
			wait()
			parent := qaRow(t, s, "deploy", "Waiting")
			if !parent.Pending || parent.Live || parent.Address != "" || parent.CanCleanHistory() {
				t.Fatalf("parent presented as an idle task or live shell: %+v", parent)
			}
			if before != "" {
				steps := s.Read(t.Context(), parent, nil)
				if len(steps) != 1 || !strings.Contains(steps[0].Text, "preparing") {
					t.Fatalf("missing first command output while waiting: %+v", steps)
				}
			}
			if list := q.cli(t, s, "ls"); !strings.Contains(list, `"deploy"`) || !strings.Contains(list, "Waiting") || !strings.Contains(list, `"build"`) || !strings.Contains(list, "Running") {
				t.Fatalf("missing waiting parent or running child:\n%s", list)
			}
			switch tc.action {
			case "kill", "child-first":
				q.cli(t, s, "kill", "deploy")
			case "down":
				q.cli(t, s, "down")
			default:
				unblock()
			}
			q.wait(t, run, tc.result == "Completed")
			parent = qaRow(t, s, "deploy", tc.result)
			if parent.Pending || parent.Live || strings.Contains(outputSummary(parent), "completed successfully") != (tc.result == "Completed") {
				t.Fatalf("incorrect final parent result: %+v", parent)
			}
			qaRow(t, s, "build", tc.result)
			switch tc.action {
			case "finish":
				qaTrace(t, s.Root(), "before", "child", "after")
			case "child-first":
				qaTrace(t, s.Root(), "child")
			default:
				qaTrace(t, s.Root(), "before", "child")
			}
		})
	}
}

func (q qaCore) nestedParents(t *testing.T) {
	for _, outcome := range []string{"Completed", "Failed", "Stopped"} {
		t.Run(outcome, func(t *testing.T) {
			url, entered, release := qaGate(t)
			s := q.project(t, `  deploy: {cmds: [{task: build}, 'echo deployed >> trace']}
  build: {cmds: [{task: compile}, 'echo built >> trace']}
  compile:
    cmds:
      - 'echo compiling >> trace; if test -f gate; then curl --noproxy "*" -fsS `+url+`; fi; test ! -f fail'
  other: {cmds: ['echo independent']}
`)
			dir := s.Root()
			if outcome == "Stopped" {
				q.wait(t, qaLaunch(t, s, "deploy"), true)
				qaRow(t, s, "build", "Completed")
				if err := os.Remove(filepath.Join(dir, "trace")); err != nil {
					t.Fatal(err)
				}
			}
			qaFile(t, dir, "gate", "")
			if outcome == "Failed" {
				qaFile(t, dir, "fail", "")
			}
			run := qaLaunch(t, s, "deploy", "other")
			entered()
			for parent, child := range map[string]string{"deploy": "build", "build": "compile"} {
				row := qaRow(t, s, parent, "Waiting")
				if !row.Pending || row.Live || row.ControlAddress() != run || row.HasOutput() || row.Detail != "Waiting for "+child {
					t.Fatalf("incorrect nested parent: %+v", row)
				}
			}
			qaRow(t, s, "compile", "Running")
			if list := q.cli(t, s, "ls"); strings.Count(list, "Waiting") != 2 || !strings.Contains(list, `"build"`) || !strings.Contains(list, `"deploy"`) {
				t.Fatalf("missing waiting parents:\n%s", list)
			}
			if outcome == "Stopped" {
				q.cli(t, s, "kill", "build")
			} else {
				release()
			}
			q.wait(t, run, outcome == "Completed")
			for _, name := range []string{"deploy", "build", "compile"} {
				qaRow(t, s, name, outcome)
			}
			if outcome == "Completed" {
				qaTrace(t, dir, "compiling", "built", "deployed")
				qaRow(t, s, "other", "Completed")
			} else {
				qaTrace(t, dir, "compiling")
			}
		})
	}
}

func (q qaCore) overlappingParents(t *testing.T) {
	for _, second := range []string{"running", "waiting"} {
		t.Run(second, func(t *testing.T) {
			nested, entered, release := qaGate(t)
			command, running, _ := qaGate(t)
			s := q.project(t, `  job:
    cmds:
      - 'echo BEGIN-{{.ID}}; if test "{{.MODE}}" = running; then curl --noproxy "*" -fsS `+command+`; fi'
      - task: nested
      - 'touch {{.ID}}.end'
  nested: {cmds: ['curl --noproxy "*" -fsS `+nested+`']}
`)
			a := qaLaunch(t, s, "job", "ID=A", "MODE=waiting")
			entered()
			parent := qaRow(t, s, "job", "Waiting")
			b := qaLaunch(t, s, "job", "ID=B", "MODE="+second)
			if second == "running" {
				running()
			} else {
				entered()
			}
			rows, err := s.List(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var target string
			var foundA bool
			for _, row := range rows {
				if row.ID != "job" {
					continue
				}
				if row.SameRun(parent) {
					foundA = row.Pending && row.ControlAddress() == a
				} else {
					target = row.ControlAddress()
				}
			}
			list := q.cli(t, s, "ls")
			if !foundA || target == "" || second == "waiting" && target != b || strings.Count(list, `"job"`) != 2 || !strings.Contains(list, target) {
				t.Fatalf("cannot target both runs independently: %+v\n%s", rows, list)
			}
			q.cli(t, s, "kill", target)
			q.wait(t, b, false)
			remaining := qaRow(t, s, "job", "Waiting")
			steps := s.Read(t.Context(), remaining, nil)
			if !remaining.SameRun(parent) || len(steps) != 1 || !strings.Contains(steps[0].Text, "BEGIN-A") {
				t.Fatalf("lost waiting run A: %+v, %+v", remaining, steps)
			}
			if list = q.cli(t, s, "ls"); strings.Count(list, `"job"`) != 1 || !strings.Contains(list, a) || !strings.Contains(list, "Waiting") {
				t.Fatal(list)
			}
			q.cli(t, s, "kill", "job")
			q.wait(t, a, false)
			release()
			if row := qaRow(t, s, "job", "Stopped"); !row.SameRun(parent) {
				t.Fatalf("wrong final run: %+v", row)
			}
			for _, name := range []string{"A.end", "B.end"} {
				if _, err := os.Stat(filepath.Join(s.Root(), name)); !os.IsNotExist(err) {
					t.Fatalf("canceled job continued: %s: %v", name, err)
				}
			}
		})
	}
}

func (q qaCore) overlappingOutput(t *testing.T) {
	first, startedA, finishA := qaGate(t)
	second, startedB, finishB := qaGate(t)
	s := q.project(t, `  job:
    cmds:
      - 'echo BEGIN-{{.ID}}'
      - cmd: 'curl --noproxy "*" -fsS {{.GATE}}; echo END-{{.ID}}; exit {{.CODE}}'
        ignore_error: true
`)
	a := qaLaunch(t, s, "job", "ID=A", "GATE="+first, "CODE=19")
	startedA()
	original := qaRow(t, s, "job", "Running")
	b := qaLaunch(t, s, "job", "ID=B", "GATE="+second, "CODE=0")
	startedB()
	rows, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected two live jobs: %+v", rows)
	}
	for _, row := range rows {
		id := "B"
		if row.SameRun(original) {
			id = "A"
		}
		steps := s.Read(t.Context(), row, nil)
		if len(steps) != 2 || !strings.Contains(steps[0].Text, "BEGIN-"+id) || steps[1].Address != row.Address {
			t.Fatalf("wrong live output for %s: %+v", id, steps)
		}
	}
	finishB()
	q.wait(t, b, true)
	if row := qaRow(t, s, "job", "Running"); !row.SameRun(original) {
		t.Fatalf("completed B hid live A: %+v", row)
	}
	finishA()
	q.wait(t, a, true)
	for range 2 {
		row := qaRow(t, s, "job", "Completed")
		steps := s.Read(t.Context(), row, nil)
		if !row.SameRun(original) || len(steps) != 2 || !strings.Contains(steps[0].Text, "BEGIN-A") ||
			!strings.Contains(steps[1].Text, "END-A") || !steps[1].Ignored || steps[1].Detail != "Exit code 19" {
			t.Fatalf("lost last finisher's ignored exit or history: %+v, %+v", row, steps)
		}
	}
}

func (q qaCore) failfast(t *testing.T) {
	fail, failing, release := qaGate(t)
	hold, running, _ := qaGate(t)
	s := q.project(t, `  job:
    cmds: ['curl --noproxy "*" -fsS {{.GATE}}; exit 23']
  pair:
    deps:
      - task: job
        vars: {GATE: `+fail+`}
      - task: job
        vars: {GATE: `+hold+`}
    cmds: ['touch unexpected']
`)
	q.cli(t, s, "pair", "-F", "--detach")
	failing()
	running()
	run := qaRow(t, s, "pair", "Waiting").ControlAddress()
	release()
	q.wait(t, run, false)
	qaRow(t, s, "pair", "Blocked")
	job := qaRow(t, s, "job", "Failed")
	steps := s.Read(t.Context(), job, nil)
	var failed, stopped bool
	for _, step := range steps {
		switch step.Status {
		case "Failed":
			failed = step.Address == job.Address && step.Detail == "Exit code 23" && !step.Ignored && strings.Contains(step.Announcement, fail)
		case "Stopped":
			stopped = step.Address != job.Address && !step.Ignored && strings.Contains(step.Announcement, hold)
		}
	}
	if len(steps) != 2 || !failed || !stopped || job.Detail != "Exit code 23" || !strings.Contains(outputSummary(job), "Task failed") {
		t.Fatalf("sibling cancellation obscured the failing command: %+v, %+v", job, steps)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "unexpected")); !os.IsNotExist(err) {
		t.Fatalf("blocked parent executed: %v", err)
	}
}

func (q qaCore) parallel(t *testing.T) {
	for _, tc := range []struct {
		policy, second string
		calls          int
	}{{"", "b", 2}, {"always", "a", 2}, {"when_changed", "b", 2}, {"when_changed", "a", 1}, {"once", "b", 1}} {
		t.Run(tc.policy+"-a"+tc.second, func(t *testing.T) {
			url, wait, unblock := qaGate(t)
			policy := ""
			if tc.policy != "" {
				policy = "    run: " + tc.policy + "\n"
			}
			s := q.project(t, `  build:
`+policy+`    cmds: ['curl --noproxy "*" -fsS `+url+`; printf %s {{.TARGET}} >> trace']
  parent:
    deps:
      - task: build
        vars: {TARGET: a}
      - task: build
        vars: {TARGET: `+tc.second+`}
    cmds: ['echo parent >> trace']
`)
			run := qaLaunch(t, s, "parent")
			for range tc.calls {
				wait()
			}
			rows, err := s.List(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			live := map[string]bool{}
			for _, row := range rows {
				if row.ID == "build" && row.Live && row.Address != "" {
					live[row.Address] = true
				}
			}
			if len(live) != tc.calls || !qaRow(t, s, "parent", "Waiting").Pending {
				t.Fatalf("missing live commands or pending parent: %+v", rows)
			}
			unblock()
			q.wait(t, run, true)
			build := qaRow(t, s, "build", "Completed")
			steps := s.Read(t.Context(), build, nil)
			if len(steps) != tc.calls {
				t.Fatalf("lost parallel output: %+v", steps)
			}
			for _, step := range steps {
				if !live[step.Address] || step.Status != "Completed" {
					t.Fatalf("incorrect command result: %+v", step)
				}
				delete(live, step.Address)
			}
			data, err := os.ReadFile(filepath.Join(s.Root(), "trace"))
			targets, finished := strings.CutSuffix(string(data), "parent\n")
			if err != nil || !finished || len(targets) != tc.calls {
				t.Fatalf("expected %d builds before parent: %q, %v", tc.calls, data, err)
			}
			if tc.calls == 2 && targets != "a"+tc.second && targets != tc.second+"a" || tc.calls == 1 && targets != "a" && targets != tc.second {
				t.Fatalf("wrong build targets: %s", targets)
			}
		})
	}
}

func (q qaCore) waitForStartupJoin(t *testing.T, address string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, err := q.client.Get(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var doc struct {
			Tasks map[string]struct{ State string }
			Done  bool
		}
		if _, err := q.client.DocGet(ctx, run.Name, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Tasks["service"].State == "Waiting" && !doc.Done {
			return
		}
		if doc.Done {
			t.Fatalf("second run finished during preparation: %+v", doc)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("second run did not wait for service startup: %+v", doc)
		case <-ticker.C:
		}
	}
}

func (q qaCore) sharedStartup(t *testing.T) {
	for _, action := range []string{"ready", "failure", "cancel-waiter"} {
		t.Run(action, func(t *testing.T) {
			prepare, preparing, release := qaGate(t)
			start, starting, ready := qaGate(t)
			s := q.project(t, `  service:
    cmds:
      - 'echo prepare >> trace; curl --noproxy "*" -fsS `+prepare+`; test ! -f fail'
      - task: initialize
      - 'echo start >> trace; curl --noproxy "*" -fsS `+start+`; echo healthy; sleep 30'
    ready: {log: healthy, interval: 30ms, timeout: 5s}
  initialize: {cmds: ['echo initialize >> trace']}
  backend: {deps: [service], cmds: ['touch backend']}
  worker: {deps: [service], cmds: ['touch worker']}
`)
			dir := s.Root()
			if action == "failure" {
				qaFile(t, dir, "fail", "")
			}
			first := qaLaunch(t, s, "backend")
			preparing()
			second := qaLaunch(t, s, "worker")
			q.waitForStartupJoin(t, second)
			qaTrace(t, dir, "prepare")
			if action == "cancel-waiter" {
				if err := s.Stop(t.Context(), qaRow(t, s, "worker", "Waiting")); err != nil {
					t.Fatal(err)
				}
				q.wait(t, second, false)
				qaRow(t, s, "worker", "Stopped")
			}
			release()
			if action == "failure" {
				q.wait(t, first, false)
				q.wait(t, second, false)
				qaRow(t, s, "backend", "Blocked")
				qaRow(t, s, "worker", "Blocked")
				qaTrace(t, dir, "prepare")
				if err := os.Remove(filepath.Join(dir, "fail")); err != nil {
					t.Fatal(err)
				}
				first = qaLaunch(t, s, "backend")
			}
			starting()
			for _, name := range []string{"backend", "worker"} {
				if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					t.Fatalf("%s ran before readiness: %v", name, err)
				}
			}
			ready()
			q.wait(t, first, true)
			qaRow(t, s, "backend", "Completed")
			if action == "ready" {
				q.wait(t, second, true)
				qaRow(t, s, "worker", "Completed")
			}
			if !qaRow(t, s, "service", "Ready").Live {
				t.Fatal("shared service stopped")
			}
			if _, err := os.Stat(filepath.Join(dir, "backend")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "worker")); action == "ready" && err != nil || action != "ready" && !os.IsNotExist(err) {
				t.Fatalf("unexpected worker result after %s: %v", action, err)
			}
			if action == "failure" {
				qaTrace(t, dir, "prepare", "prepare", "initialize", "start")
			} else {
				qaTrace(t, dir, "prepare", "initialize", "start")
			}
		})
	}
}

func (q qaCore) readiness(t *testing.T) {
	s := q.project(t, `  build:
    sources: [input]
    generates: [output]
    cmds: ['cp input output; echo build >> trace']
  service:
    deps: [build]
    generates: [initialized]
    cmds: ['echo prepare >> trace', 'echo start >> trace; touch initialized; sleep 30']
    ready: {cmd: 'test -f initialized && test -f healthy', interval: 50ms, timeout: 2s}
  client: {deps: [service], cmds: ['echo client >> trace']}
`)
	dir := s.Root()
	qaFile(t, dir, "input", "v1")
	qaFile(t, dir, "healthy", "")
	q.wait(t, qaLaunch(t, s, "client"), true)
	first := qaRow(t, s, "service", "Ready")
	qaRow(t, s, "build", "Completed")
	q.wait(t, qaLaunch(t, s, "client"), true)
	if row := qaRow(t, s, "service", "Ready"); !row.Live || row.Address != first.Address {
		t.Fatal("live service was not reused")
	}
	if row := qaRow(t, s, "build", "Up to date"); row.HasOutput() {
		t.Fatal("cached build still displays old output")
	}
	if err := os.Remove(filepath.Join(dir, "healthy")); err != nil {
		t.Fatal(err)
	}
	q.wait(t, qaLaunch(t, s, "client"), false)
	qaRow(t, s, "client", "Blocked")
	if row := qaRow(t, s, "service", "Running"); !row.Live || row.Address != first.Address {
		t.Fatal("failed recheck killed the reused service")
	}
	if err := s.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	qaFile(t, dir, "healthy", "")
	q.wait(t, qaLaunch(t, s, "client"), true)
	if row := qaRow(t, s, "service", "Ready"); !row.Live || row.Address == first.Address {
		t.Fatal("stopped service not restarted")
	}
	qaTrace(t, dir, "build", "prepare", "start", "client", "client", "prepare", "start", "client")
}
