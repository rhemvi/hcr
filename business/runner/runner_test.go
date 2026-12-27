package runner

import (
	"testing"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestStatus(t *testing.T) {
	zero, one, signal := 0, 1, 15
	for _, tc := range []struct {
		terminal core.Terminal
		want     string
	}{
		{core.Terminal{}, "Not started"},
		{core.Terminal{Address: "t1", State: "live", Reason: "killed"}, "Running"},
		{core.Terminal{Address: "t1", Reason: "killed", ExitCode: &one}, "Stopped"},
		{core.Terminal{Address: "t1", Reason: "exited", ExitCode: &zero}, "Completed"},
		{core.Terminal{Address: "t1", ExitCode: &one}, "Failed"},
		{core.Terminal{Address: "t1", Reason: "server_stop"}, "Failed"},
		{core.Terminal{Address: "t1", Signal: &signal}, "Failed"},
	} {
		if got := status(tc.terminal); got != Status(tc.want) {
			t.Errorf("%+v: got %q, want %q", tc.terminal, got, tc.want)
		}
	}
}

func TestClearTaskHistoryPreservesSiblingResults(t *testing.T) {
	run := runHistory{coordinator: core.Terminal{Labels: map[string]string{targetLabel: "build"}}}
	tasks := map[string]progress{
		"build": {State: "Up to date"},
		"test":  {State: "Failed", Address: "t5"},
	}
	change := run.prune(tasks, "build")
	if !change.updated || !change.clearTarget || change.remove || len(tasks) != 1 || tasks["test"].Address != "t5" {
		t.Fatalf("cleared unrelated history or kept fallback result: %+v, %+v", change, tasks)
	}
	delete(run.coordinator.Labels, targetLabel)
	if run.prune(tasks, "build").updated {
		t.Fatal("duplicate cleanup would rewrite an unrelated task")
	}
	if change := run.prune(tasks, "test"); !change.remove || !change.updated || len(tasks) != 0 {
		t.Fatalf("empty coordinator would remain: %+v", change)
	}
}

func TestClearProjectHistoryPreservesRunningService(t *testing.T) {
	run := runHistory{live: map[string]bool{"db": true}}
	tasks := map[string]progress{
		"db":      {State: "Ready", Address: "t2"},
		"migrate": {State: "Completed", Address: "t3"},
	}
	change := run.prune(tasks, "")
	if !change.updated || change.remove || len(tasks) != 1 || tasks["db"].State != "Ready" || run.matches("", "db") {
		t.Fatalf("lost active service: %+v, %+v", change, tasks)
	}
}

func TestHistoryOrder(t *testing.T) {
	older := core.Terminal{Address: "t9", State: "finished", CreatedMS: 1}
	newer := core.Terminal{Address: "t10", State: "finished", CreatedMS: 2}
	tie := core.Terminal{Address: "t11", State: "finished", CreatedMS: 2}
	live := core.Terminal{Address: "t1", State: "live", CreatedMS: 1}
	for _, records := range [][]core.Terminal{{older, newer, tie, live}, {live, tie, newer, older}} {
		var all, finished core.Terminal
		for _, record := range records {
			if preferred(record, all) {
				all = record
			}
			if record.State == "finished" && preferred(record, finished) {
				finished = record
			}
		}
		if all.Address != "t1" || finished.Address != "t11" {
			t.Fatalf("got live %s and finished %s", all.Address, finished.Address)
		}
	}
}
