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
	m.setMachines([]runner.MachineStatus{{Name: "offline", State: "unreachable"}})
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
	if !slices.Equal(m.rows, []runner.Row{api}) || strings.Contains(m.View().Content, "offline") {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	view = ansi.Strip(m.View().Content)
	if !slices.Equal(m.rows, []runner.Row{mini, work}) || !strings.Contains(view, "offline") || !strings.Contains(view, "unreachable") || !strings.Contains(view, "2 live") {
		t.Fatal(view)
	}
	m.key("down")
	m.key("tab")
	if m.rows[m.selected] != work {
		t.Fatal("lost remote selection in All")
	}
	m.key("shift+tab")
	if m.rows[m.selected] != work {
		t.Fatal("lost selection returning to Remote")
	}
	m.key("up")
	if m.rows[m.selected] != mini || m.key("c") != nil || m.key("d") != nil {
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

func TestRemoteMachinePaging(t *testing.T) {
	service := &tasks{machines: []runner.MachineStatus{
		{Name: "idle", State: "connected"},
		{Name: "busy", State: "connected", Live: 2, Pending: 1},
		{Name: "desktop", State: "unreachable"},
		{Name: "work", State: "unreachable"},
		{Name: "mini", State: "connected"},
		{Name: "last", State: "connected", Partial: true},
	}}
	m := setup(service)
	defer m.cancel()
	view := func() string { return ansi.Strip(m.View().Content) }
	if !strings.Contains(view(), "3 remotes unavailable") {
		t.Fatal(view())
	}
	m.key("shift+tab")
	for _, text := range []string{"4 of 6 connected", "Idle", "2 running · 1 pending", "1–5/6", "desktop"} {
		if !strings.Contains(view(), text) {
			t.Fatalf("missing %q: %s", text, view())
		}
	}
	if strings.Contains(view(), "last") {
		t.Fatal(view())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if !strings.Contains(view(), "last") || !strings.Contains(view(), "progress unavailable") {
		t.Fatal(view())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if !strings.Contains(view(), "idle") {
		t.Fatal(view())
	}
	service.rows = []runner.Row{{Machine: "busy", MachineID: "one", ID: "deploy", Live: true, Root: root}}
	m.Update(m.key("r")())
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 15})
	for range 10 {
		m.key("pgdown")
	}
	if !strings.Contains(view(), "last") || !strings.Contains(view(), "deploy") || !strings.Contains(view(), "┏") {
		t.Fatal(view())
	}
	for _, line := range strings.Split(view(), "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Fatal(line)
		}
	}
	service.machines = service.machines[:1]
	m.Update(m.key("r")())
	if !strings.Contains(view(), "idle") || strings.Contains(view(), "last") {
		t.Fatal(view())
	}
}

func TestRemoteRestartSelection(t *testing.T) {
	row := runner.Row{Machine: "mini", MachineID: "one", ID: "api", Root: root, Address: "mini/t2", Live: true}
	service := &tasks{rows: []runner.Row{row}}
	m := setup(service)
	defer m.cancel()
	m.key("shift+tab")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if !strings.Contains(ansi.Strip(m.View().Content), "R restart") {
		t.Fatal(m.View().Content)
	}
	cmd := m.key("R")
	if cmd == nil || len(service.requests) != 0 {
		t.Fatal("expected asynchronous restart")
	}
	cmd()
	if !slices.Equal(service.requests, []request{{"restart", row}}) {
		t.Fatal(service.requests)
	}
	row.Instance = "parallel"
	if row.CanRestart() {
		t.Fatal("secondary instance allowed to restart primary")
	}
	row.Instance = ""
	row.Live = false
	if row.CanRestart() {
		t.Fatal("inactive remote task allowed")
	}
}

func TestRemotePendingAndRefresh(t *testing.T) {
	waiting := runner.Row{Machine: "mini", MachineID: "one", Root: "/remote", ID: "deploy", Pending: true, Status: "Waiting"}
	service := &tasks{rows: []runner.Row{api, elsewhere, waiting}}
	m := setup(service)
	defer m.cancel()
	m.key("shift+tab")
	if !slices.Equal(m.rows, []runner.Row{waiting}) || !strings.Contains(m.View().Content, "1 pending") || strings.Contains(m.View().Content, root) {
		t.Fatal(m.View().Content)
	}
	for _, key := range []string{"d", "C"} {
		if m.key(key) != nil || m.confirm != "" {
			t.Fatalf("Remote accepted %s", key)
		}
	}
	service.rows = []runner.Row{api, elsewhere}
	m.Update(m.key("r")())
	if len(m.rows) != 0 || len(m.groups) != 0 || m.key("s") != nil || !strings.Contains(m.View().Content, "on remote machines") {
		t.Fatal(m.View().Content)
	}
	m.key("shift+tab")
	if !slices.Equal(m.rows, []runner.Row{api, elsewhere}) {
		t.Fatal(m.rows)
	}
}

func TestDashboardTabsFit(t *testing.T) {
	m := setup(&tasks{})
	defer m.cancel()
	for _, name := range []string{"All", "Project", "This PC", "Remote"} {
		for _, width := range []int{20, 30, 31, 44, 45, 80} {
			m.Update(tea.WindowSizeMsg{Width: width, Height: 16})
			line := ansi.Strip(m.tabs())
			if ansi.StringWidth(line) > width || !strings.Contains(line, name) || width >= 31 && !strings.Contains(line, "["+name+"]") {
				t.Fatalf("tab %s at width %d: %q", name, width, line)
			}
		}
		m.key("tab")
	}
}
