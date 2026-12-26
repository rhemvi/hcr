package main

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

func TestRemoteScopesAndSelection(t *testing.T) {
	mini := runner.Row{Machine: "mini", MachineID: "one", Root: root, ID: api.ID, Address: "mini/t2", Live: true, Status: "Running"}
	work := runner.Row{Machine: "work", MachineID: "two", Root: root, ID: api.ID, Address: "work/t2", Live: true, Status: "Running"}
	service := &tasks{rows: []runner.Row{work, mini, api, web}}
	m := setup(service)
	defer m.cancel()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.remoteIssue = "offline unreachable"
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"mini · demo", "work · demo", "mini/t2", "work/t2", "offline unreachable"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in %s", want, view)
		}
	}
	if len(m.groups) != 3 || m.rows[0] != api || keyOf(mini) == keyOf(work) {
		t.Fatal(m.groups)
	}
	m.key("tab")
	if !slices.Equal(m.rows, []runner.Row{api, web}) || strings.Contains(m.View().Content, "offline") {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	if !slices.Equal(m.rows, []runner.Row{api, mini, work}) {
		t.Fatal(m.rows)
	}
	m.key("down")
	if m.rows[m.selected] != mini || m.key("R") != nil || m.key("c") != nil || m.key("d") != nil {
		t.Fatal(m.View().Content)
	}
	m.Update(m.key("enter")())
	if !strings.Contains(ansi.Strip(m.View().Content), "mini · "+root) || !strings.Contains(m.View().Content, "logs for mini/t2") {
		t.Fatal(m.View().Content)
	}
	m.setRows([]runner.Row{work, mini})
	if !m.showOutput || m.rows[m.selected] != mini {
		t.Fatal("remote selection lost")
	}
	replacement := mini
	replacement.MachineID = "three"
	m.setRows([]runner.Row{work, replacement, api})
	if m.showOutput || len(m.logs) != 0 {
		t.Fatal("logs leaked to reused alias")
	}
	m.setRows([]runner.Row{mini})
	m.key("tab")
	if m.localActions() || m.key("C") != nil || m.confirm != "" {
		t.Fatal("matching remote path enabled local project actions")
	}
	m.key("s")()
	if !slices.Equal(service.requests, []request{{"stop", mini}}) {
		t.Fatal(service.requests)
	}
}
