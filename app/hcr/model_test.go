package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

const root = "/work/demo"

var (
	web       = runner.Row{Root: root, ID: "web", Local: true, Description: "Serve hello world", Status: "Not started"}
	api       = runner.Row{Root: root, ID: "api", Local: true, Address: "t2", Status: "Ready", Live: true}
	elsewhere = runner.Row{Root: "/work/elsewhere", ID: "api", Address: "t5", Status: "Running", Live: true}
)

type request struct {
	name string
	row  runner.Row
}

type tasks struct {
	receipt                     runner.Submission
	commands, rows              []runner.Row
	machines                    []runner.MachineStatus
	listErr, actionErr          error
	listCtx, readCtx, actionCtx context.Context
	requests                    []request
	reads                       []string
	logs                        string
	input                       *os.File
}

func (s *tasks) Root() string           { return root }
func (s *tasks) Commands() []runner.Row { return s.commands }

func (s *tasks) Watch(ctx context.Context, refresh func()) error {
	refresh()
	<-ctx.Done()
	return ctx.Err()
}

func (s *tasks) Inventory(ctx context.Context) (runner.Inventory, error) {
	s.listCtx = ctx
	return runner.Inventory{Rows: slices.Clone(s.rows), Machines: s.machines}, s.listErr
}

func (s *tasks) ReadHistory(ctx context.Context, row runner.Row, previous []runner.Step) ([]runner.Step, int) {
	return s.Read(ctx, row, previous), -1
}

func (s *tasks) Read(ctx context.Context, row runner.Row, _ []runner.Step) []runner.Step {
	s.readCtx = ctx
	s.reads = append(s.reads, row.Address)
	text := s.logs
	if text == "" {
		text = "logs for " + row.Address
	}
	return []runner.Step{{Address: row.Address, Status: "Running", Text: text}}
}

func (s *tasks) record(ctx context.Context, name string, row runner.Row) error {
	s.actionCtx = ctx
	s.requests = append(s.requests, request{name, row})
	return s.actionErr
}

func (s *tasks) Start(ctx context.Context, row runner.Row) (runner.Submission, error) {
	return s.receipt, s.record(ctx, "start", row)
}

func (s *tasks) Stop(ctx context.Context, row runner.Row) error {
	return s.record(ctx, "stop", row)
}

func (s *tasks) Restart(ctx context.Context, row runner.Row) (runner.Submission, error) {
	return s.receipt, s.record(ctx, "restart", row)
}

func (s *tasks) Down(ctx context.Context) error {
	return s.record(ctx, "down", runner.Row{})
}

func (s *tasks) CleanHistory(ctx context.Context, scope runner.HistoryScope) (bool, error) {
	return true, s.record(ctx, "clean-history", runner.Row{Root: scope.Root, ID: scope.Task})
}

func (s *tasks) Attach(ctx context.Context, row runner.Row, input *os.File, output io.Writer) error {
	s.input = input
	if _, err := io.WriteString(output, "terminal "+row.Address); err != nil {
		return err
	}
	return s.record(ctx, "attach", row)
}

func loadRows(m *dashboard) {
	m.watchCtx, m.cancelWatch = context.WithCancel(m.ctx)
	msg := m.refresh()().(listed)
	if fetch := msg.inventory.Remotes; fetch != nil {
		rows, machines, err := fetch(m.watchCtx)
		msg.inventory.Rows = append(msg.inventory.Rows, rows...)
		msg.inventory.Machines, msg.inventory.Remotes, msg.err = machines, nil, err
	}
	m.Update(msg)
}

func setup(s *tasks) *dashboard {
	m := newDashboard(s, "/tmp/missing.sock")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 17})
	loadRows(m)
	return m
}

func TestParallelTaskSelection(t *testing.T) {
	first := runner.Row{Root: root, ID: "build", Local: true, Address: "t2", Status: "Running", Live: true}
	second := runner.Row{Root: root, ID: "build", Instance: "t3", Address: "t3", Status: "Running", Live: true}
	s := &tasks{rows: []runner.Row{first, second}}
	m := setup(s)
	m.setRows(s.rows)
	if m.rows[m.selected].Address != "t2" {
		t.Fatal("refresh moved selection to a parallel command")
	}
	m.key("l")
	m.setRows(s.rows)
	m.Update(m.key("s")())
	if !slices.Equal(s.requests, []request{{"stop", second}}) {
		t.Fatalf("stopped the wrong parallel command: %v", s.requests)
	}
}

func TestCardNavigationAndOwnedStop(t *testing.T) {
	s := &tasks{commands: []runner.Row{web}, rows: []runner.Row{web, api, elsewhere}}
	m := newDashboard(s, "socket")
	for _, key := range []string{"s", "R", "d", "a"} {
		if m.key(key) != nil {
			t.Fatalf("accepted %s before first list", key)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 17})
	loadRows(m)
	if !strings.Contains(m.View().Content, "elsewhere") || len(s.reads) != 0 {
		t.Fatal(m.View().Content)
	}
	for _, key := range []string{"right", "h", "l", "left", "j", "up", "down"} {
		m.key(key)
	}
	if m.rows[m.selected] != elsewhere || m.key("R") != nil || m.key("u") != nil || strings.Contains(m.View().Content, "R restart") {
		t.Fatal(m.View().Content)
	}
	stop := m.key("s")
	for _, key := range []string{"s", "R", "a", "d", "r"} {
		if m.key(key) != nil {
			t.Fatalf("accepted %s while stopping", key)
		}
	}
	s.rows = []runner.Row{api, elsewhere, web}
	s.rows[1].Address = "t6"
	_, refresh := m.Update(stop())
	m.Update(refresh())
	if !slices.Equal(s.requests, []request{{"stop", elsewhere}}) || m.rows[m.selected].Address != "t6" {
		t.Fatalf("requests %v, %s", s.requests, m.View().Content)
	}
	m.key("d")
	_, refresh = m.Update(m.key("enter")())
	m.Update(refresh())
	if s.requests[1].name != "down" {
		t.Fatal(s.requests)
	}
	m.key("up")
	m.Update(m.key("R")())
	if s.requests[2] != (request{"restart", api}) {
		t.Fatal(s.requests)
	}
}

func TestSelectedTaskDescription(t *testing.T) {
	task := web
	task.Description = "Serve the application\nwith \x1b[32mlive reload\x1b[0m on port 8080"
	task.Detail = "Waiting for database"
	m := setup(&tasks{rows: []runner.Row{task, api}})
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "\nweb  "+root) || !strings.Contains(view, "\nServe the application with live reload on port 8080\nWaiting for database\n") {
		t.Fatal(view)
	}
	m.key("right")
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "\napi  "+root) || strings.Contains(view, "port 8080") || strings.Contains(view, "Waiting for database") {
		t.Fatal(view)
	}
}

func TestProjectViewsAndScopedActions(t *testing.T) {
	waiting := runner.Row{Root: "/work/payments", ID: "worker", Pending: true, Status: "Waiting"}
	s := &tasks{rows: []runner.Row{web, api, waiting, elsewhere}}
	m := setup(s)
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 32})
	check := func(want ...string) {
		t.Helper()
		view := ansi.Strip(m.View().Content)
		for _, label := range want {
			if !strings.Contains(view, label) {
				t.Fatalf("missing %q:\n%s", label, view)
			}
		}
	}
	check("[All]", "Current project · demo", "Other projects · elsewhere", "payments", "1 pending", "2 live", "d stop local project")
	m.key("l")
	m.key("tab")
	check("[Project]", "web", "1 live")
	if m.rows[m.selected] != api || strings.Contains(m.View().Content, "elsewhere") {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	check("[This PC]", "2 live", "1 pending")
	if !slices.Equal(m.rows, []runner.Row{api, elsewhere, waiting}) || m.key("d") != nil || strings.Contains(m.View().Content, "stop local project") {
		t.Fatal(m.View().Content)
	}
	m.key("right")
	m.key("down")
	m.key("l")
	if m.rows[m.selected] != elsewhere || m.key("R") != nil {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	check("[Remote]", "No running or pending tasks on remote machines.")
	m.key("tab")
	check("[All]", "web")
	m.key("shift+tab")
	check("[Remote]")
	m.key("shift+tab")
	m.key("down")
	if m.rows[m.selected] != elsewhere {
		t.Fatal(m.View().Content)
	}
	m.Update(m.key("enter")())
	m.key("tab")
	check("logs for t5")
	s.rows = []runner.Row{web, waiting}
	m.Update(m.key("r")())
	check("[This PC]", "worker")
	if m.showOutput || strings.Contains(m.View().Content, "logs for t5") {
		t.Fatal(m.View().Content)
	}
	m.Update(m.key("s")())
	if !slices.Equal(s.requests, []request{{"stop", waiting}}) {
		t.Fatal(s.requests)
	}
}

func TestUpToDateTaskAcrossViews(t *testing.T) {
	local := runner.Row{Root: root, ID: "install", Local: true, Status: "Up to date"}
	s := &tasks{rows: []runner.Row{local, elsewhere}}
	m := setup(s)
	if !slices.Equal(m.rows, []runner.Row{local, elsewhere}) {
		t.Fatalf("unexpected All cards: %+v", m.rows)
	}
	m.key("tab")
	if !slices.Equal(m.rows, []runner.Row{local}) {
		t.Fatalf("unexpected Project cards: %+v", m.rows)
	}
	m.key("tab")
	if !slices.Equal(m.rows, []runner.Row{elsewhere}) {
		t.Fatalf("unexpected This PC cards: %+v", m.rows)
	}
	m.key("tab")
	if len(m.rows) != 0 {
		t.Fatalf("unexpected Remote cards: %+v", m.rows)
	}
	m.key("tab")
	s.rows = []runner.Row{local}
	m.Update(m.key("r")())
	if !slices.Equal(m.rows, []runner.Row{local}) || strings.Contains(m.View().Content, "Other projects") {
		t.Fatal(m.View().Content)
	}
}

func TestEmptyProjectSwitchAndGroupScrolling(t *testing.T) {
	s := &tasks{rows: []runner.Row{elsewhere, {Root: "/work/other", ID: "cache", Address: "t9", Live: true, Status: "Running"}}}
	m := setup(s)
	m.key("tab")
	if !strings.Contains(m.View().Content, "No tasks in this project") || m.key("s") != nil {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 13})
	m.key("j")
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "cache") || !strings.Contains(view, "t9") || strings.Contains(view, "t5") {
		t.Fatal(view)
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 22})
	m.key("k")
	if m.rows[m.selected] != elsewhere {
		t.Fatal(m.View().Content)
	}
	s.rows = []runner.Row{web}
	m.Update(m.key("r")())
	if !strings.Contains(m.View().Content, "No running or pending") {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	if len(m.rows) != 0 || !strings.Contains(m.View().Content, "on remote machines") {
		t.Fatal(m.View().Content)
	}
	m.key("tab")
	if !strings.Contains(m.View().Content, "web") {
		t.Fatal(m.View().Content)
	}
}

func TestEmptyDirectoryAndDisappearingApps(t *testing.T) {
	s := &tasks{}
	m := setup(s)
	if !strings.Contains(m.View().Content, "Taskfile") || m.key("s") != nil || m.key("enter") != nil {
		t.Fatal(m.View().Content)
	}
	s.rows = []runner.Row{elsewhere}
	m.Update(m.key("r")())
	for _, key := range []string{"u", "d", "R"} {
		if m.key(key) != nil {
			t.Fatalf("accepted %s on foreign task", key)
		}
	}
	m.Update(m.key("enter")())
	if !strings.Contains(m.View().Content, "logs for t5") {
		t.Fatal(m.View().Content)
	}
	s.rows = nil
	m.Update(m.key("r")())
	if !strings.Contains(m.View().Content, "No running") || strings.Contains(m.View().Content, "logs for") {
		t.Fatal(m.View().Content)
	}
}

func TestEventsDuringRefresh(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}}
	m := setup(s)
	defer m.cancel()
	first := m.key("r")()
	s.rows[0].Status, s.rows[0].Live = "Stopped", false
	event := taskEvent{ctx: m.watchCtx}
	m.Update(event)
	m.Update(event)
	_, refresh := m.Update(first)
	if refresh == nil {
		t.Fatal("lost the stop event while loading tasks")
	}
	_, next := m.Update(refresh())
	if next != nil || m.rows[0].Status != "Stopped" {
		t.Fatalf("expected one final refresh and no idle work: %s", m.View().Content)
	}
}

func TestDisconnectInvalidatesOutstandingList(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}}
	m := setup(s)
	defer m.cancel()
	stale := m.key("r")()
	old := m.watchCtx
	m.Update(taskEvent{ctx: old, err: io.EOF})
	m.Update(stale)
	if m.connected || old.Err() == nil || m.key("s") != nil || !strings.Contains(m.View().Content, "stale") {
		t.Fatal(m.View().Content)
	}
	s.rows[0].Live, s.rows[0].Status = false, "Completed"
	_, retry := m.Update(reconnect{})
	commands := retry().(tea.BatchMsg)
	done := make(chan tea.Msg, 1)
	go func() { done <- commands[0]() }()
	_, connected := m.Update(commands[1]())
	m.Update(connected().(tea.BatchMsg)[1]())
	m.Update(taskEvent{ctx: old, err: io.EOF})
	if !m.connected || m.rows[0].Status != "Completed" {
		t.Fatal(m.View().Content)
	}
	m.key("q")
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("event subscription survived quit")
	}
}

func TestStartAndStopWaitForCore(t *testing.T) {
	s := &tasks{rows: []runner.Row{web, api}}
	m := setup(s)
	check := func(status string) {
		t.Helper()
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, status) || m.key("s") != nil || m.key("R") != nil {
			t.Fatalf("expected %s without duplicate actions:\n%s", status, view)
		}
	}
	start := m.key("s")
	check("Starting")
	_, refresh := m.Update(start())
	m.Update(refresh())
	check("Starting")
	m.key("right")
	if !strings.Contains(m.View().Content, "s stop") {
		t.Fatal("start blocked a different task")
	}
	m.key("left")
	s.rows[0].Address, s.rows[0].Live, s.rows[0].Status = "t1", true, "Running"
	m.Update(m.key("r")())
	if !strings.Contains(m.View().Content, "Running") || !strings.Contains(m.View().Content, "s stop") {
		t.Fatal(m.View().Content)
	}
	stop := m.key("s")
	check("Stopping")
	_, refresh = m.Update(stop())
	m.Update(refresh())
	check("Stopping")
	s.rows[0].Live, s.rows[0].Status = false, "Stopped"
	m.Update(m.key("r")())
	if !strings.Contains(m.View().Content, "Stopped") || m.key("s") == nil {
		t.Fatal(m.View().Content)
	}
	if len(s.requests) != 2 || s.requests[0].name != "start" || s.requests[1].name != "stop" {
		t.Fatal(s.requests)
	}
}

func TestRestartWaitsForNewRunAndAllowsRetryAfterFailure(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}}
	m := setup(s)
	_, refresh := m.Update(m.key("R")())
	s.rows[0].Live, s.rows[0].Status = false, "Stopped"
	m.Update(refresh())
	if !strings.Contains(m.View().Content, "Starting") || m.key("s") != nil {
		t.Fatal("previous run's exit ended the restart")
	}
	s.rows[0].Address, s.rows[0].Status = "", "Not started"
	m.Update(m.key("r")())
	if !strings.Contains(m.View().Content, "Starting") || m.key("s") != nil {
		t.Fatal("losing the old terminal allowed a duplicate launch")
	}
	s.rows[0].Address, s.rows[0].Status = "t3", "Failed"
	m.Update(m.key("r")())
	if !strings.Contains(m.View().Content, "Failed") || !strings.Contains(m.View().Content, "s start") {
		t.Fatal(m.View().Content)
	}
	s.actionErr = errors.New("launch rejected")
	_, refresh = m.Update(m.key("s")())
	m.Update(refresh())
	if !strings.Contains(m.View().Content, "launch rejected") || m.key("s") == nil {
		t.Fatal(m.View().Content)
	}
}

func TestMutationInvalidatesListAndLogs(t *testing.T) {
	s := &tasks{rows: []runner.Row{web, api}, actionErr: errors.New("transport failed")}
	m := setup(s)
	old := m.key("r")()
	start := m.key("s")
	if m.key("s") != nil || m.key("r") != nil {
		t.Fatal("accepted mutation or list while pending")
	}
	_, cmd := m.Update(start())
	if cmd != nil || m.key("s") != nil || !slices.Equal(s.requests, []request{{"start", web}}) {
		t.Fatalf("did not wait for outstanding list: %v", s.requests)
	}
	_, refresh := m.Update(old)
	if refresh == nil || m.key("s") != nil {
		t.Fatal("pre-mutation list enabled actions")
	}
	s.rows[0].Address, s.rows[0].Live, s.rows[0].Status = "t4", true, "Starting"
	m.Update(refresh())
	if !strings.Contains(m.View().Content, "transport failed") || !strings.Contains(m.View().Content, "Starting") {
		t.Fatal(m.View().Content)
	}
	s.listErr = errors.New("lost socket")
	m.Update(m.key("r")())
	for _, key := range []string{"s", "R", "d", "a"} {
		if m.key(key) != nil {
			t.Fatalf("accepted %s after list error", key)
		}
	}
	for _, part := range []string{"stale", "/tmp/missing.sock", "hc server start", "t4"} {
		if !strings.Contains(m.View().Content, part) {
			t.Fatalf("missing %q: %s", part, m.View().Content)
		}
	}
	s.listErr = nil
	loadRows(m)
	if m.key("s") == nil || len(s.requests) != 1 {
		t.Fatal(m.View().Content)
	}
}

func TestStaleLogsAfterReopenAndAddressChange(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}, logs: "stale read"}
	m := setup(s)
	old := m.key("enter")()
	m.key("esc")
	if s.readCtx.Err() == nil {
		t.Fatal("read not canceled on Esc")
	}
	s.logs = ""
	current := m.key("enter")()
	m.Update(old)
	if strings.Contains(m.View().Content, "stale read") {
		t.Fatal(m.View().Content)
	}
	m.Update(current)
	if !strings.Contains(m.View().Content, "logs for t2") {
		t.Fatal(m.View().Content)
	}
	old = m.readOutput()()
	s.rows[0].Address = "t3"
	m.Update(m.key("r")())
	m.Update(old)
	if strings.Contains(m.View().Content, "logs for t2") {
		t.Fatal(m.View().Content)
	}
	m.key("esc")
	m.Update(m.key("enter")())
	if !strings.Contains(m.View().Content, "logs for t3") {
		t.Fatal(m.View().Content)
	}
}

func TestQuitCancelsReadsButNotLaunch(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}}
	m := setup(s)
	m.key("enter")()
	if m.key("q") == nil || s.listCtx.Err() == nil || s.readCtx.Err() == nil || len(s.requests) != 0 {
		t.Fatal("quit should only cancel dashboard work")
	}
	s.rows = []runner.Row{web}
	m = setup(s)
	launch := m.key("s")
	if m.key("q") != nil {
		t.Fatal("quit before launch was dispatched")
	}
	_, quit := m.Update(launch())
	if _, ok := quit().(tea.QuitMsg); !ok || s.actionCtx.Err() != nil || !slices.Equal(s.requests, []request{{"start", web}}) {
		t.Fatal("quit interrupted detached start")
	}
}

func TestCleanHistoryResetsLogsAndScopesProjectShortcut(t *testing.T) {
	finished := web
	finished.Status, finished.Address = "Completed", "t3"
	s := &tasks{rows: []runner.Row{finished, api, elsewhere}}
	m := setup(s)
	m.Update(m.key("enter")())
	if !strings.Contains(m.View().Content, "logs for t3") {
		t.Fatal(m.View().Content)
	}
	clean := m.key("c")
	if clean == nil || m.key("c") != nil {
		t.Fatal("expected one cleanup")
	}
	_, refresh := m.Update(clean())
	s.rows[0] = web
	m.Update(refresh())
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Not started") || strings.Contains(view, "logs for t3") || m.key("c") != nil {
		t.Fatal(view)
	}
	m.key("esc")
	m.key("down")
	if m.rows[m.selected] != elsewhere || m.key("c") != nil {
		t.Fatal("live task offered cleanup")
	}
	m.key("C")
	_, refresh = m.Update(m.key("enter")())
	m.Update(refresh())
	want := []request{
		{"clean-history", runner.Row{Root: root, ID: web.ID}},
		{"clean-history", runner.Row{Root: root}},
	}
	if !slices.Equal(s.requests, want) {
		t.Fatal(s.requests)
	}
	for _, name := range []string{"Remote", "This PC"} {
		m.key("shift+tab")
		if m.key("C") != nil || m.confirm != "" {
			t.Fatalf("%s allowed project cleanup", name)
		}
	}
}

func TestWaitingAndTaskStates(t *testing.T) {
	s := &tasks{rows: []runner.Row{web}}
	m := setup(s)
	for _, state := range []string{"Not started", "Starting", "Running", "Ready", "Completed", "Failed", "Timed out", "Blocked", "Stopped"} {
		s.rows[0].Status = runner.Status(state)
		s.rows[0].Live = state == "Starting" || state == "Running" || state == "Ready"
		m.Update(m.key("r")())
		if !strings.Contains(m.View().Content, state) {
			t.Fatalf("missing %s: %s", state, m.View().Content)
		}
	}
	row := &s.rows[0]
	row.Status, row.Pending, row.Detail = "Waiting", true, "Waiting for database readiness"
	m.Update(m.key("r")())
	if !strings.Contains(m.View().Content, row.Detail) || !strings.Contains(m.View().Content, "s stop") || m.key("a") != nil {
		t.Fatal(m.View().Content)
	}
	if m.key("enter") != nil || !strings.Contains(m.View().Content, row.Detail) || strings.Contains(m.View().Content, "Not started") {
		t.Fatal(m.View().Content)
	}
	m.key("esc")
	m.Update(m.key("s")())
	if !slices.Equal(s.requests, []request{{"stop", *row}}) {
		t.Fatal(s.requests)
	}
}

type attachSession struct{ *dashboard }

func (m attachSession) Init() tea.Cmd { return m.key("a") }

func (m attachSession) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := m.dashboard.Update(msg)
	if _, ok := msg.(listed); ok {
		return m, m.key("q")
	}
	return m, cmd
}

func TestInteractiveAttachReturnsToDashboard(t *testing.T) {
	input, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer writer.Close()
	var out bytes.Buffer
	s := &tasks{rows: []runner.Row{api}, actionErr: errors.New("attach failed")}
	m := setup(s)
	s.rows[0].Status, s.rows[0].Live = "Stopped", false
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p := tea.NewProgram(attachSession{m}, tea.WithContext(ctx), tea.WithWindowSize(m.width, m.height), tea.WithInput(input), tea.WithOutput(&out), tea.WithoutRenderer(), tea.WithoutSignalHandler())
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if s.input != input || !strings.Contains(out.String(), "terminal t2") || !slices.Equal(s.requests, []request{{"attach", api}}) {
		t.Fatalf("unexpected attach: %v", s.requests)
	}
	if !strings.Contains(m.View().Content, "Stopped") || !strings.Contains(m.View().Content, "attach failed") {
		t.Fatal(m.View().Content)
	}
}

func TestLiveOutputWithoutStatusChanges(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}, logs: "first"}
	m := setup(s)
	defer m.cancel()
	_, tick := m.Update(m.key("enter")())
	s.logs = "later"
	_, read := m.Update(tick())
	m.Update(read())
	if m.listing || !strings.Contains(m.View().Content, "later") {
		t.Fatal(m.View().Content)
	}
}

func TestOutputPauseWhileLive(t *testing.T) {
	s := &tasks{rows: []runner.Row{api}, logs: "first\n" + strings.Repeat("middle\n", 25) + "last"}
	m := setup(s)
	m.Update(m.key("enter")())
	s.logs = "later"
	pending := m.readOutput()()
	m.key("g")
	m.Update(pending)
	m.Update(m.key("r")())
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "first") || !strings.Contains(view, "Paused") || strings.Contains(view, "later") {
		t.Fatal(view)
	}
	m.Update(m.key("G")())
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "later") || strings.Contains(view, "Paused") {
		t.Fatal(view)
	}
}

func TestUpToDateLogWithoutTerminal(t *testing.T) {
	const message = `task: Task "frontend:install" is up to date`
	for _, detail := range []string{message, ""} {
		row := runner.Row{Root: root, ID: "frontend:install", Local: true, Status: "Up to date", Detail: detail}
		m := setup(&tasks{rows: []runner.Row{row}})
		if !strings.Contains(m.View().Content, good.Render("Up to date")) || m.key("enter") != nil {
			t.Fatal(m.View().Content)
		}
		view := ansi.Strip(m.View().Content)
		if strings.Contains(view, "No commands") || strings.Contains(view, "Completed") || !strings.Contains(view, "Up to date") || strings.Count(view, message) != strings.Count(detail, message) {
			t.Fatal(view)
		}
	}
}

func TestIgnoredCommandLog(t *testing.T) {
	for _, announcement := range []string{"task: [cleanup] exit 13", ""} {
		row := runner.Row{Root: root, ID: "cleanup", Address: "t1", Status: "Completed"}
		m := setup(&tasks{rows: []runner.Row{row}})
		m.key("enter")
		m.Update(output{ctx: t.Context(), steps: []runner.Step{
			{Announcement: announcement, Address: "t1", Status: "Failed", Detail: "Exit code 13", Ignored: true},
		}})
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "t1  ✗ Exit code 13 · error ignored") || !strings.Contains(view, "Task completed successfully") || strings.Contains(view, "Task failed") {
			t.Fatal(view)
		}
	}
}

func TestOutputShowsSilentBuildAndFailedStep(t *testing.T) {
	row := web
	row.Address, row.Status, row.Detail = "t2", "Failed", "Exit code 3"
	m := setup(&tasks{rows: []runner.Row{row}})
	m.key("enter")
	m.Update(output{ctx: t.Context(), steps: []runner.Step{
		{Announcement: "task: [web] mkdir -p .bin", Address: "t1", Status: "Completed"},
		{Announcement: "task: [web] go build .", Address: "t2", Status: "Failed", Detail: "Exit code 3", Text: "main.go:1: bad import"},
	}})
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"mkdir -p .bin", "t1  ✓", "go build .", "t2  ✗", "main.go:1: bad import", "Task failed · Exit code 3"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q: %s", want, view)
		}
	}
	m.key("esc")
	row.Address, row.Status, row.Detail = "", "Blocked", "Blocked by db: Readiness check timed out after 1s"
	m = setup(&tasks{rows: []runner.Row{row}})
	if m.key("enter") != nil {
		t.Fatal("blocked task tried to read a terminal")
	}
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "No commands were executed") || !strings.Contains(view, "Blocked by db") || !strings.Contains(view, "timed out") {
		t.Fatal(view)
	}
}

func TestLogTailAndResize(t *testing.T) {
	s := &tasks{rows: []runner.Row{api, web}, logs: "first\n" + strings.Repeat("older\n", 100) + "\x1b[31mlast\x1b[0m\x1b]0;title\a\r\x07\tline\n"}
	m := setup(s)
	m.Update(m.key("enter")())
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "last    line") || strings.Contains(view, "first") || strings.Contains(view, "title") || strings.ContainsAny(view, "\x1b\r\a") {
		t.Fatal(view)
	}
	m.key("k")
	if strings.Contains(m.View().Content, "last    line") {
		t.Fatal("scroll did not move")
	}
	m.key("G")
	if !strings.Contains(m.View().Content, "last    line") {
		t.Fatal("tail not restored")
	}
	m.key("esc")
	for _, size := range []tea.WindowSizeMsg{{Width: 48, Height: 9}, {Width: 14, Height: 4}, {Width: 1, Height: 1}} {
		m.Update(size)
		lines := strings.Split(m.View().Content, "\n")
		if len(lines) > size.Height {
			t.Fatal(lines)
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > size.Width {
				t.Fatalf("too wide: %s", line)
			}
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 45, Height: 11})
	m.key("j")
	if !strings.Contains(m.View().Content, "hello world") || strings.Contains(m.View().Content, "api") {
		t.Fatal(m.View().Content)
	}
}

func TestProjectConfirmation(t *testing.T) {
	for _, key := range []string{"d", "C"} {
		s := &tasks{rows: []runner.Row{api, elsewhere}}
		m := setup(s)
		m.key("down")
		if m.key(key) != nil || m.confirm != key || m.key("s") != nil || m.key("tab") != nil {
			t.Fatal("project confirmation did not capture input")
		}
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, root) || strings.Contains(view, elsewhere.Root) || !strings.Contains(view, "Esc cancel") || !strings.Contains(view, "Enter") {
			t.Fatal(view)
		}
		if key == "d" && (!strings.Contains(view, "1 running") || !strings.Contains(view, "api")) {
			t.Fatal(view)
		}
		m.key("esc")
		if m.confirm != "" || len(s.requests) != 0 || m.rows[m.selected] != elsewhere {
			t.Fatal("cancel changed task or selection")
		}
		m.key(key)
		m.Update(tea.WindowSizeMsg{Width: 16, Height: 4})
		if m.key("enter") != nil {
			t.Fatal("confirmed without visible target")
		}
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.key(key)
		m.disconnect(errors.New("offline"))
		if m.confirm != "" {
			t.Fatal("confirmation survived disconnect")
		}
	}
}

func TestConfirmationFitsAfterResize(t *testing.T) {
	rows := []runner.Row{api, api, api}
	m := setup(&tasks{rows: rows})
	for _, key := range []string{"d", "C"} {
		m.key(key)
		for _, size := range []tea.WindowSizeMsg{{Width: 99, Height: 22}, {Width: 28, Height: 7}} {
			m.Update(size)
			view := ansi.Strip(m.View().Content)
			if !strings.Contains(view, root) || !strings.Contains(view, "Esc cancel   Enter ") {
				t.Fatal(view)
			}
			if key == "d" && size.Height == 7 && !strings.Contains(view, "… 3 more") {
				t.Fatal(view)
			}
			lines := strings.Split(view, "\n")
			if len(lines) > size.Height {
				t.Fatal(view)
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > size.Width {
					t.Fatal(view)
				}
			}
		}
		m.key("esc")
	}
}

func TestDashboardHelpAndShortLogs(t *testing.T) {
	m := setup(&tasks{rows: []runner.Row{api}})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, logs := range []bool{false, true} {
		if logs {
			m.Update(m.key("enter")())
		}
		if !strings.Contains(m.View().Content, "Ctrl+] detach") {
			t.Fatal(m.View().Content)
		}
		m.key("?")
		if !strings.Contains(m.View().Content, "Keyboard shortcuts") || m.key("s") != nil || m.key("a") != nil || m.key("d") != nil || m.confirm != "" {
			t.Fatal(m.View().Content)
		}
		m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
		m.key("j")
		if m.helpOffset != 1 {
			t.Fatal("help did not scroll")
		}
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.key("esc")
		if m.help || m.showOutput != logs || m.helpOffset != 0 {
			t.Fatal("help changed view")
		}
	}
	for _, key := range []string{"up", "k", "g", "home"} {
		m.key(key)
		if m.paused {
			t.Fatalf("%s paused short output", key)
		}
	}
	m.steps = []runner.Step{{Text: strings.Repeat("output\n", 40), Status: "Running"}}
	m.formatOutput()
	m.key("up")
	if !m.paused {
		t.Fatal("scroll did not pause")
	}
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 80, Height: 60})
	if m.paused || cmd == nil {
		t.Fatal("resize did not resume live output")
	}
}

func TestStableCardLayoutAndTaskSuffixes(t *testing.T) {
	rows := []runner.Row{web, api, web, web, web, web}
	rows[2].ID = "backend:payments:integration:setup"
	rows[3].ID = "backend:payments:integration:cleanup"
	rows[3].Detail = "detail"
	m := setup(&tasks{rows: rows})
	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 21}, {Width: 56, Height: 14}, {Width: 40, Height: 10}, {Width: 120, Height: 30}} {
		m.Update(size)
		footerHeight := len(m.footer())
		for i := range rows {
			m.selected = i
			view := ansi.Strip(m.View().Content)
			if len(m.footer()) != footerHeight || size.Width == 80 && (strings.Count(view, "╭") != 5 || !strings.Contains(view, "setup") || !strings.Contains(view, "cleanup")) {
				t.Fatal(view)
			}
			for _, line := range strings.Split(view, "\n") {
				if ansi.StringWidth(line) > size.Width {
					t.Fatal(line)
				}
			}
		}
	}
	for width := 3; width <= 30; width++ {
		name := middle("测试:payments:部署:1", width)
		if ansi.StringWidth(name) > width || !strings.HasSuffix(name, "1") {
			t.Fatalf("width %d: %s", width, name)
		}
	}
}

func TestShortcutHintsStayTogether(t *testing.T) {
	m := setup(&tasks{rows: []runner.Row{api}})
	for width := 33; width <= 140; width++ {
		m.width = width
		hints := m.hints(api, true, 2)
		if len(hints) > 2 || !strings.Contains(hints[0], "a attach · Ctrl+] detach") {
			t.Fatalf("width %d: %s", width, hints)
		}
		for _, line := range hints {
			if ansi.StringWidth(line) > width || strings.Contains(line, "…") {
				t.Fatalf("width %d: %s", width, line)
			}
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 99, Height: 22})
	view := ansi.Strip(m.View().Content)
	for _, hint := range []string{"? help", "Ctrl+] detach", "d stop local project", "C clean project history", "r refresh"} {
		if !strings.Contains(view, hint) {
			t.Fatalf("missing %q: %s", hint, view)
		}
	}
	if got := ansi.Strip(hintLines(14, 1, "? help", "C clean history", "s run")[0]); got != "? help   s run" {
		t.Fatal(got)
	}
}

func TestDashboardWatchNotice(t *testing.T) {
	for _, key := range []string{"s", "R"} {
		s := &tasks{commands: []runner.Row{web}, rows: []runner.Row{web}, receipt: runner.Submission{WatchIgnored: true}}
		m := setup(s)
		_, refresh := m.Update(m.key(key)())
		m.Update(refresh())
		if !strings.Contains(ansi.Strip(m.View().Content), "Watch ignored. Running once.") {
			t.Fatalf("%s: %s", key, m.View().Content)
		}
		m.cancel()
	}
}
