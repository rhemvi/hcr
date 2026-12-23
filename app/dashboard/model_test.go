package dashboard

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
	commands, rows              []runner.Row
	listErr, actionErr          error
	listCtx, readCtx, actionCtx context.Context
	requests                    []request
	reads                       []string
	logs                        string
	input                       *os.File
}

func (s *tasks) Root() string           { return root }
func (s *tasks) Commands() []runner.Row { return s.commands }

func (s *tasks) List(ctx context.Context) ([]runner.Row, error) {
	s.listCtx = ctx
	return slices.Clone(s.rows), s.listErr
}

func (s *tasks) Read(ctx context.Context, row runner.Row) (string, error) {
	s.readCtx = ctx
	s.reads = append(s.reads, row.Address)
	if s.logs != "" {
		return s.logs, nil
	}
	return "logs for " + row.Address, nil
}

func (s *tasks) record(ctx context.Context, name string, row runner.Row) error {
	s.actionCtx = ctx
	s.requests = append(s.requests, request{name, row})
	return s.actionErr
}

func (s *tasks) Start(ctx context.Context, row runner.Row) error {
	return s.record(ctx, "start", row)
}

func (s *tasks) Stop(ctx context.Context, row runner.Row) error {
	return s.record(ctx, "stop", row)
}

func (s *tasks) Restart(ctx context.Context, row runner.Row) error {
	return s.record(ctx, "restart", row)
}

func (s *tasks) Down(ctx context.Context) error {
	return s.record(ctx, "down", runner.Row{})
}

func (s *tasks) Attach(ctx context.Context, row runner.Row, input *os.File, output io.Writer) error {
	s.input = input
	if _, err := io.WriteString(output, "terminal "+row.Address); err != nil {
		return err
	}
	return s.record(ctx, "attach", row)
}

func setup(s *tasks) *Model {
	m := New(s, "/tmp/missing.sock")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 17})
	m.Update(m.Init()())
	return m
}

func TestCardNavigationAndOwnedStop(t *testing.T) {
	s := &tasks{commands: []runner.Row{web}, rows: []runner.Row{web, api, elsewhere}}
	m := New(s, "socket")
	for _, key := range []string{"s", "R", "d", "a"} {
		if m.key(key) != nil {
			t.Fatalf("accepted %s before first list", key)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 17})
	m.Update(m.Init()())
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
	_, refresh = m.Update(m.key("d")())
	m.Update(refresh())
	if s.requests[1].name != "down" {
		t.Fatal(s.requests)
	}
	m.key("left")
	m.Update(m.key("R")())
	if s.requests[2] != (request{"restart", api}) {
		t.Fatal(s.requests)
	}
}

func TestEmptyDirectoryAndDisappearingApps(t *testing.T) {
	s := &tasks{}
	m := setup(s)
	if !strings.Contains(m.View().Content, "Taskfile") || m.key("s") != nil || m.key("enter") != nil {
		t.Fatal(m.View().Content)
	}
	s.rows = []runner.Row{elsewhere}
	s.rows[0].Live, s.rows[0].Status = false, "Failed"
	m.Update(m.key("r")())
	for _, key := range []string{"u", "d", "s", "R", "a"} {
		if m.key(key) != nil {
			t.Fatalf("accepted %s on foreign, exited task", key)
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
	m.Update(m.key("r")())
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

func TestWaitingAndTaskStates(t *testing.T) {
	s := &tasks{rows: []runner.Row{web}}
	m := setup(s)
	for _, state := range []string{"Not started", "Starting", "Running", "Ready", "Completed", "Failed", "Timed out", "Blocked", "Stopped"} {
		s.rows[0].Status = state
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

type attachSession struct{ *Model }

func (m attachSession) Init() tea.Cmd { return m.key("a") }

func (m attachSession) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := m.Model.Update(msg)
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
	s := &tasks{rows: []runner.Row{elsewhere}, actionErr: errors.New("attach failed")}
	m := setup(s)
	s.rows[0].Status, s.rows[0].Live = "Stopped", false
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p := tea.NewProgram(attachSession{m}, tea.WithContext(ctx), tea.WithWindowSize(m.width, m.height), tea.WithInput(input), tea.WithOutput(&out), tea.WithoutRenderer(), tea.WithoutSignalHandler())
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if s.input != input || !strings.Contains(out.String(), "terminal t5") || !slices.Equal(s.requests, []request{{"attach", elsewhere}}) {
		t.Fatalf("unexpected attach: %v", s.requests)
	}
	if !strings.Contains(m.View().Content, "Stopped") || !strings.Contains(m.View().Content, "attach failed") {
		t.Fatal(m.View().Content)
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
