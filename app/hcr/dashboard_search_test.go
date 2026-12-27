package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

func enterQuery(m *dashboard, key, text string) {
	m.key(key)
	m.key("ctrl+u")
	for _, r := range text {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m.key("enter")
}

func TestDashboardComposedFilters(t *testing.T) {
	remote := runner.Row{Machine: "Mini", MachineID: "one", Root: "/srv/Demo", ID: "web", Registered: true, Description: "Serve hello 世界"}
	other := remote
	other.Root = "/srv/other"
	s := &tasks{rows: []runner.Row{web, remote, api, other}, machines: []runner.MachineStatus{{Name: "Mini"}, {Name: "Office"}}}
	m := setup(s)
	defer m.cancel()
	enterQuery(m, "/", "SERVE hello")
	if len(m.rows) != 3 || len(s.requests) != 0 || m.ctx.Err() != nil || m.confirm != "" {
		t.Fatalf("search executed a command or missed a description: %s", m.View().Content)
	}
	enterQuery(m, "p", "Demo")
	enterQuery(m, "m", "min")
	if !slices.Equal(m.rows, []runner.Row{remote}) || len(m.machines) != 1 || m.machines[0].Name != "Mini" {
		t.Fatal(m.View().Content)
	}
	m.key("shift+tab")
	m.Update(m.key("r")())
	if !slices.Equal(m.rows, []runner.Row{remote}) || strings.Contains(m.View().Content, "Office") {
		t.Fatal(m.View().Content)
	}
	m.key("/")
	m.Update(tea.PasteMsg{Content: " 世界x"})
	if len(m.rows) != 0 || !strings.Contains(m.View().Content, "No matching tasks") {
		t.Fatal(m.View().Content)
	}
	m.key("backspace")
	m.key("backspace")
	if !slices.Equal(m.rows, []runner.Row{remote}) || !strings.Contains(m.View().Content, "世▏") {
		t.Fatal(m.View().Content)
	}
	m.key("esc")
	if !strings.Contains(m.View().Content, "/serve hello") {
		t.Fatal(m.View().Content)
	}
	enterQuery(m, "/", "qsCRa?d")
	if len(m.rows) != 0 || m.ctx.Err() != nil || len(s.requests) != 0 || m.help || m.confirm != "" {
		t.Fatal("keys escaped the prompt")
	}
	m.key("esc")
	if len(m.rows) != 2 || len(m.machines) != 2 {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	enterQuery(m, "m", "local")
	if !slices.Equal(m.rows, []runner.Row{web, api}) || m.localActions() {
		t.Fatal(m.View().Content)
	}
	m.key("right")
	m.key("/")
	m.key("w")
	m.key("esc")
	if m.rows[m.selected] != api {
		t.Fatal("cancel lost selection")
	}
}

func TestDashboardRegisteredRemoteLifecycle(t *testing.T) {
	remote := runner.Row{Machine: "mini", MachineID: "one", Root: root, ID: "web", Registered: true, Status: runner.StatusNotStarted}
	s := &tasks{rows: []runner.Row{web, remote}}
	m := setup(s)
	defer m.cancel()
	m.key("down")
	for _, key := range []string{"c", "C", "d", "R"} {
		if m.key(key) != nil || m.confirm != "" {
			t.Fatalf("remote accepted %q", key)
		}
	}
	m.key("shift+tab")
	if !slices.Equal(m.rows, []runner.Row{remote}) || !strings.Contains(m.View().Content, "s start") {
		t.Fatal(m.View().Content)
	}
	cmd := m.key("s")
	if cmd == nil || len(s.requests) != 0 {
		t.Fatal("expected asynchronous start")
	}
	_, refresh := m.Update(cmd())
	if !slices.Equal(s.requests, []request{{"start", remote}}) {
		t.Fatal(s.requests)
	}
	s.rows[1].Status, s.rows[1].Address = runner.StatusCompleted, "mini/t3"
	s.rows[1].CreatedMS, s.rows[1].FinishedMS = 1000, 3250
	m.Update(refresh())
	if !strings.Contains(m.View().Content, "duration 2s") || m.key("c") != nil {
		t.Fatal(m.View().Content)
	}
	m.Update(m.key("enter")())
	if m.key("c") != nil || !strings.Contains(m.View().Content, "logs for mini/t3") || strings.Contains(m.View().Content, "clean history") {
		t.Fatal(m.View().Content)
	}
	m.key("esc")
	m.key("tab")
	if m.rows[m.selected] != s.rows[1] || !strings.Contains(m.View().Content, "s start") {
		t.Fatal(m.View().Content)
	}
}

func TestDashboardLogSearch(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}, logs: "first ERROR.\n" + strings.Repeat("normal\n", 40) + "last Error. error.\nerror!"}
	m := setup(s)
	defer m.cancel()
	m.Update(m.key("enter")())
	pending := m.readOutput()()
	enterQuery(m, "/", "error.")
	m.Update(pending)
	if !m.paused || s.readCtx.Err() == nil || !strings.Contains(ansi.Strip(m.View().Content), "first ERROR.") {
		t.Fatal(m.View().Content)
	}
	for _, step := range []struct{ key, count, text, match string }{
		{"n", "2/3", "last Error.", "Error."},
		{"n", "3/3", "last Error.", "error."},
		{"n", "1/3", "first ERROR.", "ERROR."},
		{"N", "3/3", "last Error.", "error."},
	} {
		m.key(step.key)
		rendered := m.View().Content
		view := ansi.Strip(rendered)
		if !strings.Contains(view, step.count) || !strings.Contains(view, step.text) || !strings.Contains(rendered, accent.Reverse(true).Render(step.match)) {
			t.Fatal(view)
		}
	}
	m.key("/")
	m.key("q")
	m.key("esc")
	if !strings.Contains(m.View().Content, "3/3") || !m.showOutput {
		t.Fatal(m.View().Content)
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 9, Height: 6}, {Width: 1, Height: 1}, {Width: 72, Height: 24}} {
		m.Update(size)
		if !m.paused || len(m.search.matches) != 3 || m.search.current != 2 {
			t.Fatal(m.View().Content)
		}
		assertDashboardFits(t, m)
	}
	enterQuery(m, "/", "missing")
	m.key("N")
	if !strings.Contains(m.View().Content, "No matches") {
		t.Fatal(m.View().Content)
	}
	s.logs = "live again"
	m.Update(m.key("G")())
	if m.paused || !strings.Contains(m.View().Content, s.logs) || strings.Contains(m.View().Content, "missing") {
		t.Fatal(m.View().Content)
	}
}

func TestDashboardSearchOnPendingReadAndRunChange(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}, logs: "first response\n" + strings.Repeat("other\n", 40)}
	m := setup(s)
	defer m.cancel()
	read := m.key("enter")
	enterQuery(m, "/", "first")
	m.Update(read())
	if !m.paused || !strings.Contains(ansi.Strip(m.View().Content), "first response") {
		t.Fatal(m.View().Content)
	}
	s.rows[0].Address, s.logs = "t8", "replacement output"
	_, read = m.Update(m.key("r")())
	if read == nil || m.paused || m.search.query != "" {
		t.Fatal("search prevented reading the replacement run")
	}
	m.Update(read())
	if !strings.Contains(m.View().Content, s.logs) || strings.Contains(m.View().Content, "first") {
		t.Fatal(m.View().Content)
	}
}

func TestDashboardStyledSearchAndSmallTerminals(t *testing.T) {
	m := setup(&tasks{rows: []runner.Row{api}})
	defer m.cancel()
	m.key("enter")
	m.steps = []runner.Step{{Status: "Running"}}
	m.styled = "\x1b[31m猫Ab\x1b[0mC猫\nABC"
	enterQuery(m, "/", "abc")
	for _, width := range []int{1, 3, 5, 11, 23, 80} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 6})
		if len(m.search.matches) != 2 {
			t.Fatal(m.View().Content)
		}
		assertDashboardFits(t, m)
		m.key("n")
		assertDashboardFits(t, m)
	}
	m.key("esc")
	m.key("p")
	m.Update(tea.PasteMsg{Content: "\x1b]0;title\a\n/very/long/项目"})
	for width := 1; width <= 30; width++ {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 4})
		assertDashboardFits(t, m)
	}
}

func assertDashboardFits(t *testing.T, m *dashboard) {
	t.Helper()
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) > m.height {
		t.Fatal(lines)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > m.width {
			t.Fatalf("too wide at %d: %s", m.width, line)
		}
	}
}

func TestDashboardElapsedTimes(t *testing.T) {
	row := api
	row.CreatedMS = uint64(time.Now().Add(-5 * time.Minute).UnixMilli())
	m := setup(&tasks{rows: []runner.Row{row}})
	defer m.cancel()
	if !strings.Contains(m.View().Content, "up 5m") || !m.ticking {
		t.Fatal(m.View().Content)
	}
	row.Live = false
	row.Status = runner.StatusFailed
	row.FinishedMS = row.CreatedMS + 280
	m.setRows([]runner.Row{row})
	_, cmd := m.Update(elapsedTick{})
	if cmd != nil || !strings.Contains(m.View().Content, "duration 280ms") {
		t.Fatal(m.View().Content)
	}
	row.FinishedMS = row.CreatedMS - 1
	if m.elapsed(row) != "" {
		t.Fatal("invalid timestamp produced negative duration")
	}
}
