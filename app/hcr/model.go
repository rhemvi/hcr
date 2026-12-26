package main

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/rhemvi/hcr/business/runner"
)

type dashboardService interface {
	Root() string
	Commands() []runner.Row
	Watch(context.Context, func()) error
	Overview(context.Context) ([]runner.Row, []runner.MachineStatus, error)
	Start(context.Context, runner.Row) error
	Stop(context.Context, runner.Row) error
	Restart(context.Context, runner.Row) error
	Down(context.Context) error
	CleanHistory(context.Context, runner.HistoryScope) (bool, error)
	Read(context.Context, runner.Row, []runner.Step) []runner.Step
	ReadHistory(context.Context, runner.Row, []runner.Step) ([]runner.Step, int)
	Attach(context.Context, runner.Row, *os.File, io.Writer) error
}

type dashboard struct {
	service       dashboardService
	ctx           context.Context
	cancel        context.CancelFunc
	socket        string
	scope         scope
	all           []runner.Row
	active        []runner.Row
	rows          []runner.Row
	groups        []projectGroup
	bands         []cardBand
	selected      int
	width, height int

	connected      bool
	listErr        error
	listing        bool
	generation     uint64
	watchCtx       context.Context
	cancelWatch    context.CancelFunc
	dirty          bool
	pending        bool
	syncing        bool
	notice         string
	machines       []runner.MachineStatus
	machinePage    int
	remoteIssue    string
	connectedCount int
	transitions    map[taskKey]transition

	confirm     string
	help        bool
	helpOffset  int
	showOutput  bool
	cancelRead  context.CancelFunc
	readID      uint64
	steps       []runner.Step
	styled      string
	styledIndex int
	logs        []string
	scroll      int
	paused      bool
	complete    bool
}

type outputTick uint64

type listed struct {
	machines   []runner.MachineStatus
	generation uint64
	rows       []runner.Row
	err        error
}

type output struct {
	ctx    context.Context
	steps  []runner.Step
	stream *observation
	styled string
}

type taskKey struct{ machine, root, id, instance string }

type transition struct {
	previous runner.Row
	status   string
}

type changed struct {
	target taskKey
	notice string
	err    error
}

func keyOf(row runner.Row) taskKey {
	return taskKey{row.MachineID, row.Root, row.ID, row.Instance}
}

func (t transition) confirmed(row runner.Row) bool {
	if t.status == "Stopping" {
		return !row.Live && !row.Pending || !row.SameRun(t.previous) || row.Address != t.previous.Address
	}
	if row.Status == "Not started" {
		return false
	}
	if !row.SameRun(t.previous) {
		return true
	}
	if t.previous.Live || t.previous.Pending {
		return false
	}
	return row.Live || row.Pending || row.Status != t.previous.Status
}

func (m *dashboard) reconcile(rows []runner.Row) {
	for target, change := range m.transitions {
		i := slices.IndexFunc(rows, func(row runner.Row) bool { return keyOf(row) == target })
		if i < 0 || change.confirmed(rows[i]) {
			delete(m.transitions, target)
		}
	}
}

func newDashboard(service dashboardService, socket string) *dashboard {
	ctx, cancel := context.WithCancel(context.Background())
	m := &dashboard{
		service: service, ctx: ctx, cancel: cancel, socket: socket,
		transitions: make(map[taskKey]transition),
	}
	m.setRows(service.Commands())
	return m
}

func (m *dashboard) Init() tea.Cmd {
	return m.subscribe()
}

func (m *dashboard) refresh() tea.Cmd {
	if m.listing || m.pending || m.watchCtx == nil || m.watchCtx.Err() != nil {
		return nil
	}
	m.listing = true
	m.dirty = false
	service, ctx, generation := m.service, m.watchCtx, m.generation
	return func() tea.Msg {
		rows, machines, err := service.Overview(ctx)
		return listed{machines, generation, rows, err}
	}
}

func (m *dashboard) applyList(msg listed) tea.Cmd {
	m.listing = false
	if msg.generation != m.generation {
		return m.refresh()
	}
	if msg.err != nil {
		return m.disconnect(msg.err)
	}
	resume := !m.connected || m.syncing
	m.syncing = false
	m.listErr = nil
	m.connected = true
	m.setMachines(msg.machines)
	m.reconcile(msg.rows)
	readID := m.readID
	m.setRows(msg.rows)
	if !m.localActions() {
		m.confirm = ""
	}
	var next tea.Cmd
	if m.dirty {
		next = m.refresh()
	}
	if resume || m.readID != readID {
		return tea.Batch(next, m.readOutput())
	}
	return next
}

func (m *dashboard) stopRead() {
	m.readID++
	if m.cancelRead != nil {
		m.cancelRead()
		m.cancelRead = nil
	}
}

func (m *dashboard) resetLogs() {
	m.steps, m.logs = nil, nil
	m.styled = ""
	m.scroll = 0
	m.paused, m.complete = false, false
	m.stopRead()
}

func (m *dashboard) readOutput() tea.Cmd {
	if !m.showOutput || !m.connected || m.cancelRead != nil || m.syncing || m.paused || m.complete {
		return nil
	}
	row := m.rows[m.selected]
	if !row.HasOutput() {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelRead = cancel
	service, previous := m.service, m.steps
	return func() tea.Msg {
		steps, index := service.ReadHistory(ctx, row, previous)
		if index >= 0 && ctx.Err() == nil {
			return observe(ctx, service, row, steps, index)
		}
		return output{ctx: ctx, steps: steps}
	}
}

func (m *dashboard) applyOutput(msg output) tea.Cmd {
	if msg.ctx.Err() != nil {
		return nil
	}
	if m.logs == nil || m.styled != msg.styled || !slices.Equal(m.steps, msg.steps) {
		m.steps, m.styled = msg.steps, msg.styled
		if msg.stream != nil {
			m.styledIndex = msg.stream.index
		}
		m.formatOutput()
	}
	if msg.stream != nil {
		return msg.stream.next
	}
	m.stopRead()
	m.complete = !slices.ContainsFunc(msg.steps, func(step runner.Step) bool {
		return step.Status == "Running" || step.Address != "" && step.Problem != ""
	})
	if m.complete {
		return nil
	}
	id := m.readID
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return outputTick(id) })
}

func (m *dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		m.helpOffset = min(m.helpOffset, m.helpLimit())
		if m.showOutput {
			m.formatOutput()
			if m.paused && m.scroll == 0 {
				m.paused = false
				return m, m.readOutput()
			}
		}
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	case taskEvent:
		if msg.ctx.Err() == nil {
			if msg.err != nil {
				return m, m.disconnect(msg.err)
			}
			m.watchCtx = msg.ctx
			m.dirty = true
			return m, tea.Batch(msg.next, m.refresh())
		}
	case reconnect:
		if m.cancelWatch == nil {
			return m, m.subscribe()
		}
	case outputTick:
		if uint64(msg) == m.readID {
			return m, m.readOutput()
		}
	case listed:
		return m, m.applyList(msg)
	case streamEnded:
		if msg.ctx.Err() == nil {
			return m, msg.fallback(m.service, m.rows[m.selected], m.steps)
		}
	case output:
		return m, m.applyOutput(msg)
	case changed:
		m.pending = false
		if m.ctx.Err() != nil {
			return m, tea.Quit
		}
		if msg.err != nil {
			delete(m.transitions, msg.target)
			m.notice = singleLine(msg.err.Error())
		} else {
			m.notice = msg.notice
		}
		return m, m.refresh()
	}
	return m, nil
}

func (m *dashboard) key(key string) tea.Cmd {
	if key != "ctrl+c" {
		if m.confirm != "" {
			action := m.confirm
			switch key {
			case "esc", "n", "q":
				m.confirm = ""
			case "enter":
				m.confirm = ""
				if m.localActions() && m.canConfirm() {
					return m.action(action)
				}
			}
			return nil
		}
		if m.help {
			switch key {
			case "esc", "?", "q":
				m.help = false
			case "up", "k":
				m.helpOffset = max(0, m.helpOffset-1)
			case "down", "j":
				m.helpOffset = min(m.helpLimit(), m.helpOffset+1)
			}
			return nil
		}
	}
	switch key {
	case "?":
		m.help, m.helpOffset = true, 0
		return nil
	case "q", "ctrl+c":
		m.cancel()
		if m.pending {
			return nil
		}
		return tea.Quit
	case "r":
		m.notice = ""
		if m.cancelWatch == nil {
			return m.subscribe()
		}
		return m.refresh()
	}
	if !m.showOutput && (key == "tab" || key == "shift+tab") {
		delta := scope(1)
		if key == "shift+tab" {
			delta = -1
		}
		m.scope = (m.scope + delta + scope(len(scopeNames))) % scope(len(scopeNames))
		m.filter(true)
		return nil
	}
	if !m.showOutput && m.scope == remoteActive && (key == "pgup" || key == "pgdown") {
		size := m.machinePageSize(m.height - len(m.footer()) - 2)
		if size > 0 {
			last := (len(m.machines) - 1) / size
			m.machinePage = min(m.machinePage, last)
			if key == "pgup" {
				m.machinePage = max(0, m.machinePage-1)
			} else {
				m.machinePage = min(last, m.machinePage+1)
			}
		}
		return nil
	}
	if len(m.rows) == 0 || m.ctx.Err() != nil {
		return nil
	}
	if key == "a" || key == "c" {
		return m.action(key)
	}
	if m.showOutput {
		switch key {
		case "esc", "enter":
			m.showOutput = false
			m.resetLogs()
		case "g", "home", "k", "up":
			if len(m.logs) <= m.outputHeight() {
				return nil
			}
			m.paused = true
			m.stopRead()
			top := max(0, len(m.logs)-m.outputHeight())
			m.scroll = min(m.scroll+1, top)
			if key == "g" || key == "home" {
				m.scroll = top
			}
		case "j", "down":
			m.scroll = max(0, m.scroll-1)
			if m.scroll > 0 {
				return nil
			}
			fallthrough
		case "G", "end":
			m.scroll, m.paused = 0, false
			return m.readOutput()
		}
		return nil
	}
	switch key {
	case "left", "h":
		m.move(-1, 0)
	case "right", "l":
		m.move(1, 0)
	case "up", "k":
		m.move(0, -1)
	case "down", "j":
		m.move(0, 1)
	case "enter":
		m.showOutput = true
		return m.readOutput()
	case "d", "C":
		if m.connected && !m.syncing && m.localActions() {
			m.confirm = key
		}
	case "s", "R":
		return m.action(key)
	}
	return nil
}

func (m *dashboard) localActions() bool {
	return (m.scope == allProjects || m.scope == localProject) && len(m.groups) > 0 &&
		m.groups[0].machine == "" && m.groups[0].root == m.service.Root()
}

func (m *dashboard) action(key string) tea.Cmd {
	if !m.connected || m.syncing {
		return nil
	}
	service, row := m.service, m.rows[m.selected]
	target := keyOf(row)
	var cmd tea.Cmd
	var action func(context.Context, runner.Row) error
	var status string
	switch {
	case key == "d" && m.localActions():
		cmd = func() tea.Msg { return changed{err: service.Down(context.Background())} }
	case key == "C" && m.localActions():
		cmd = m.cleanHistory(runner.HistoryScope{Root: service.Root()})
	case m.transitions[target].status != "":
		return nil
	case key == "c" && row.CanCleanHistory():
		cmd = m.cleanHistory(runner.HistoryScope{Root: row.Root, Task: row.ID})
	case key == "a" && row.Live && row.Address != "":
		cmd = tea.Exec(&attachment{ctx: m.ctx, service: service, row: row}, func(err error) tea.Msg { return changed{err: err} })
	case key == "s" && (row.Live || row.Pending):
		action, status = service.Stop, "Stopping"
	case key == "s" && row.Local:
		action, status = service.Start, "Starting"
	case key == "R" && row.CanRestart():
		action, status = service.Restart, "Starting"
	default:
		return nil
	}
	if action != nil {
		m.transitions[target] = transition{previous: row, status: status}
		cmd = func() tea.Msg { return changed{target: target, err: action(context.Background(), row)} }
	}
	m.stopRead()
	m.notice = ""
	m.generation++
	m.pending = true
	m.syncing = true
	return cmd
}

func (m *dashboard) cleanHistory(scope runner.HistoryScope) tea.Cmd {
	service := m.service
	return func() tea.Msg {
		cleaned, err := service.CleanHistory(context.Background(), scope)
		return changed{notice: historyMessage(cleaned), err: err}
	}
}

type attachment struct {
	ctx     context.Context
	service dashboardService
	row     runner.Row
	input   *os.File
	output  io.Writer
}

func (a *attachment) SetStdin(r io.Reader)  { a.input, _ = r.(*os.File) }
func (a *attachment) SetStdout(w io.Writer) { a.output = w }

// Core sends a single PTY stream, with no separate stderr.
func (*attachment) SetStderr(io.Writer) {}

func (a *attachment) Run() error {
	if a.input == nil {
		return errors.New("attach requires terminal input")
	}
	return a.service.Attach(a.ctx, a.row, a.input, a.output)
}
