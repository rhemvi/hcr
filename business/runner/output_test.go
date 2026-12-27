package runner

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestTaskOutputOwnershipAndCache(t *testing.T) {
	const root, run = "/app", "hcr-run-new"
	zero := 0
	row := Row{Root: root, ID: "build", Address: "t5", run: run}
	p := progress{run: run, Address: row.Address}
	terminals := make(map[string]core.Terminal)
	for i, l := range []map[string]string{
		labels(root, row.ID, application, run),
		labels(root, "db", application, run),
		labels(root, row.ID, application, "hcr-run-old"),
		labels("/other", row.ID, application, run),
		labels(root, row.ID, application, run),
		labels(root, row.ID, deferred, run),
	} {
		address := fmt.Sprintf("t%d", i+1)
		terminals[address] = core.Terminal{Address: address, Labels: l, State: "finished", ExitCode: &zero}
		p.Steps = append(p.Steps, commandStep{Announcement: "command " + address, Address: address})
	}
	row.setOutput(p, terminals)
	previous := []Step{{Address: "t1", Status: "Completed", Text: "prepare"}, {}, {}, {}, {Address: "t5", Status: "Completed", Text: "build"}, {Address: "t6", Status: "Completed", Text: "cleanup"}}
	steps := (&Service{}).Read(t.Context(), row, previous)
	if len(steps) != 6 || steps[0].Text != "prepare" || steps[4].Text != "build" || steps[5].Text != "cleanup" {
		t.Fatal(steps)
	}
	for _, step := range steps[1:4] {
		if step.Problem != "Terminal output unavailable" || step.Address != "" {
			t.Fatalf("exposed a different task, run or project: %+v", step)
		}
	}
}

func TestIgnoredFailureRequiresMatchingTaskSuccess(t *testing.T) {
	code := 13
	term := core.Terminal{Address: "t1", State: "finished", ExitCode: &code, Labels: map[string]string{runLabel: "current"}}
	for _, tc := range []struct {
		state, run, reason string
		ignored            bool
	}{
		{"Completed", "current", "exited", true},
		{"Failed", "current", "exited", false},
		{"Ready", "current", "exited", false},
		{"Completed", "previous", "exited", false},
		{"Completed", "current", "killed", false},
	} {
		term.Reason = tc.reason
		p := progress{State: Status(tc.state), run: tc.run}
		if got := p.commandResult(term, false); got.Ignored != tc.ignored {
			t.Fatalf("%+v: got %+v", tc, got)
		}
	}
}

func TestParallelFailureAndOutput(t *testing.T) {
	e := engine{doc: snapshot{Tasks: make(map[string]progress)}, running: map[string]int{"build": 2}}
	e.record("build", progress{State: "Running", Address: "t1"}, commandStep{Address: "t1"})
	e.record("build", progress{State: "Running", Address: "t2"}, commandStep{Address: "t2"})
	e.running["build"]--
	e.record("build", progress{State: "Failed", Detail: "Task failed"})
	e.record("build", progress{State: "Running", Address: "t3"}, commandStep{Address: "t3"})
	e.running["build"]--
	e.record("build", progress{State: "Completed"})
	p := e.doc.Tasks["build"]
	if p.State != "Failed" || len(p.Steps) != 3 || p.Steps[0].Address != "t1" || p.Steps[2].Address != "t3" {
		t.Fatalf("successful sibling obscured failure or output: %+v", p)
	}
}

func TestFailfastPreservesFailureAcrossSiblingCancellation(t *testing.T) {
	for _, running := range []int{0, 1} {
		e := engine{doc: snapshot{Tasks: make(map[string]progress)}, running: map[string]int{"build": 2}}
		e.record("build", progress{State: "Running", Address: "t1"}, commandStep{Address: "t1"})
		e.record("build", progress{State: "Running", Address: "t2"}, commandStep{Address: "t2"})
		e.running["build"] = running
		e.record("build", progress{State: "Failed", Detail: "Task failed"})
		e.running["build"] = 0
		e.record("build", progress{State: "Stopped"})
		step := e.doc.Tasks["build"]
		if step.State != "Failed" || step.Detail != "Task failed" || len(step.Steps) != 2 {
			t.Fatalf("running siblings %d: %+v", running, step)
		}
	}
}

func TestTaskHistoryBoundedAndReset(t *testing.T) {
	e := &engine{doc: snapshot{Tasks: make(map[string]progress)}}
	for i := range 200 {
		address := fmt.Sprintf("t%d", i)
		e.record("build", progress{State: "Running", Address: address}, commandStep{Address: address, Announcement: strings.Repeat("界", 1200)})
	}
	e.record("build", progress{State: "Completed"})
	p := e.doc.Tasks["build"]
	if !p.Omitted || len(p.Steps) > 64 || p.Steps[len(p.Steps)-1].Address != "t199" || !utf8.ValidString(p.Steps[0].Announcement) {
		t.Fatal("missing last step, omitted-command warning or invalid Unicode")
	}
	e.record("build", progress{State: "Running", Address: "t200"}, commandStep{Address: "t200", Announcement: "rebuild"})
	p = e.doc.Tasks["build"]
	if p.Omitted || len(p.Steps) != 1 || p.Steps[0].Announcement != "rebuild" {
		t.Fatal("new execution retained previous commands")
	}
	for i := range 150 {
		e.record(fmt.Sprintf("task%d", i), progress{State: "Running"}, commandStep{Announcement: strings.Repeat("<", 3000)})
	}
	data, err := json.Marshal(e.doc)
	if err != nil || len(data) >= 1<<20 {
		t.Fatalf("Core document too large: %d bytes, %v", len(data), err)
	}
}

func TestUpToDateReplacesPreviousCommandOutput(t *testing.T) {
	e := &engine{doc: snapshot{Tasks: make(map[string]progress)}}
	e.record("install", progress{State: "Running", Address: "t1"}, commandStep{Address: "t1", Announcement: "install"})
	e.record("install", progress{State: "Completed"})
	const message = `task: Task "install" is up to date`
	e.record("install", progress{State: "Up to date", Detail: message})
	p := e.doc.Tasks["install"]
	row := Row{ID: "install", Address: p.Address}
	row.setOutput(p, nil)
	if row.HasOutput() || p.Detail != message || e.stepBytes != 0 {
		t.Fatalf("stale command history after skip: %+v", p)
	}
}

func TestReadinessFailurePreservesStepsAndBlocksDependent(t *testing.T) {
	e := &engine{doc: snapshot{Tasks: make(map[string]progress)}}
	e.record("api", progress{State: "Waiting", Detail: "Waiting for db, build"})
	e.record("db", progress{State: "Starting", Address: "t1"}, commandStep{Address: "t1", Announcement: "serve"})
	e.record("db", progress{State: "Timed out", Detail: "Readiness check timed out after 2s"})
	e.record("db", progress{State: "Failed"})
	e.record("api", progress{State: "Blocked", Detail: "db"})
	db, api := e.doc.Tasks["db"], e.doc.Tasks["api"]
	if db.State != "Timed out" || len(db.Steps) != 1 || db.Address != "t1" || api.Detail != "Blocked by db: Readiness check timed out after 2s" || len(api.Steps) != 0 {
		t.Fatalf("db=%+v api=%+v", db, api)
	}
}

func TestReadHistoryLeavesOnlyActiveStepToObserver(t *testing.T) {
	previous := []Step{{Address: "t1", Status: "Completed", Text: "prepare"}, {Address: "t2", Status: "Running", Text: "old output"}}
	row := Row{Address: "t2", Live: true, output: &taskOutput{steps: []Step{
		{Address: "t1", Status: "Completed"}, {Address: "t2", Status: "Running"},
	}}}
	s := &Service{}
	steps, live := s.ReadHistory(t.Context(), row, previous)
	if live != 1 || steps[0].Text != "prepare" || steps[1].Text != "" || steps[1].Problem != "" {
		t.Fatalf("steps=%+v live=%d", steps, live)
	}
	row.Live = false
	row.output.steps[1].Status = "Completed"
	steps, live = s.ReadHistory(t.Context(), row, previous)
	if live != -1 || steps[1].Text != "" || steps[1].Problem == "" {
		t.Fatalf("expected a fresh final read: %+v live=%d", steps, live)
	}
}
