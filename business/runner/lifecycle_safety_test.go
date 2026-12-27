package runner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

func TestLocalStopIdentity(t *testing.T) {
	const root, id, run = "/srv/api", "serve", "hcr-run-original"
	live := Row{ID: id, Root: root, Address: "t1", Live: true, run: run, CreatedMS: 100}
	app := core.Terminal{Address: "t1", Name: terminalName(root, id), Labels: labels(root, id, application, run), CreatedMS: 100}
	pending := Row{ID: id, Root: root, coordinator: "t2", Pending: true, run: run, CreatedMS: 90}
	coord := core.Terminal{Address: "t2", Name: run, Labels: labels(root, run, coordinator, run), CreatedMS: 90}
	if !live.matchesControl(app) || !pending.matchesControl(coord) {
		t.Fatal("valid local task rejected")
	}
	for _, row := range []Row{live, pending} {
		term := app
		if row.Pending {
			term = coord
		}
		changed := row
		changed.run = "hcr-run-other"
		if changed.matchesControl(term) {
			t.Fatal("different run accepted")
		}
		changed = row
		changed.Root = "/srv/other"
		if changed.matchesControl(term) {
			t.Fatal("different project accepted")
		}
		term.CreatedMS++
		if row.matchesControl(term) {
			t.Fatal("reused terminal accepted")
		}
	}
	live.ID = "other"
	if live.matchesControl(app) {
		t.Fatal("different command accepted")
	}
	pending.coordinator, pending.CreatedMS = app.Address, app.CreatedMS
	if pending.matchesControl(app) {
		t.Fatal("application accepted for coordinator cancellation")
	}
}

func TestShutdownAggregatesAcrossPhases(t *testing.T) {
	s := New(project.Project{}, core.Client{Socket: filepath.Join(t.TempDir(), "unavailable.sock")}, "")
	plan := Shutdown{
		coordinators: []core.Terminal{{Name: "hcr-run-first", Address: "t1"}, {Name: "hcr-run-second", Address: "t2"}},
		terminals:    []core.Terminal{{Name: "first", Address: "t3"}, {Name: "second", Address: "t4"}},
	}
	err := s.Shutdown(t.Context(), plan)
	if err == nil {
		t.Fatal("shutdown succeeded with unavailable Core")
	}
	for _, want := range []string{"doc.get", "terminal.list", "(t1)", "(t2)", "(t3)", "(t4)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s from shutdown failures: %v", want, err)
		}
	}
}

func TestShutdownIncludesOnlyNewChildrenOfPlannedRuns(t *testing.T) {
	const root, run = "/srv/app", "hcr-run-planned"
	child := func(address, dir, owner string) core.Terminal {
		return core.Terminal{Address: address, State: "live", Labels: labels(dir, "build", application, owner)}
	}
	plan := Shutdown{
		coordinators: []core.Terminal{{Name: run, Labels: labels(root, run, coordinator, run)}},
		terminals:    []core.Terminal{child("t1", root, "hcr-run-original")},
	}
	plan.includeLateStarts([]core.Terminal{
		child("t1", root, run), child("t2", "/srv/other", run), child("t3", root, "hcr-run-other"), child("t4", root, run),
	})
	if len(plan.terminals) != 2 || plan.terminals[0].Labels[runLabel] != "hcr-run-original" || plan.terminals[1].Address != "t4" {
		t.Fatalf("unexpected cleanup targets: %+v", plan.terminals)
	}
}
