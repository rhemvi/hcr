package main

import (
	"context"
	"io"
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/rhemvi/hcr/business/runner"
)

type dashboardService interface {
	Root() string
	Commands() []runner.Row
	Watch(context.Context, func()) error
	Inventory(context.Context) (runner.Inventory, error)
	Start(context.Context, runner.Row) (runner.Submission, error)
	Stop(context.Context, runner.Row) error
	Restart(context.Context, runner.Row) (runner.Submission, error)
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
	filters       cardFilters
	prompt        searchPrompt
	search        logSearch
	ticking       bool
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
	remoteListing  bool
	nextRemote     tea.Cmd
	generation     uint64
	watchCtx       context.Context
	cancelWatch    context.CancelFunc
	dirty          bool
	pending        bool
	syncing        bool
	notice         string
	allMachines    []runner.MachineStatus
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

type listed struct {
	inventory  runner.Inventory
	generation uint64
	err        error
}

type remoteListed struct {
	rows       []runner.Row
	machines   []runner.MachineStatus
	generation uint64
	err        error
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
		inventory, err := service.Inventory(ctx)
		return listed{inventory, generation, err}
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
	inventory := msg.inventory
	rows := inventory.Rows
	var remote, next tea.Cmd
	m.nextRemote = nil
	if fetch := inventory.Remotes; fetch != nil {
		if sameMachines(m.allMachines, inventory.Machines) {
			inventory.Machines = m.allMachines
			for _, row := range m.all {
				if row.Machine != "" {
					rows = append(rows, row)
				}
			}
		}
		ctx, generation := m.watchCtx, m.generation
		remote = func() tea.Msg {
			rows, machines, err := fetch(ctx)
			return remoteListed{rows, machines, generation, err}
		}
		if m.remoteListing {
			m.nextRemote, remote = remote, nil
		}
		m.remoteListing = true
	}
	if m.dirty {
		next = m.refresh()
	}
	return tea.Batch(m.updateRows(rows, inventory.Machines, resume), next, remote)
}

func sameMachines(a, b []runner.MachineStatus) bool {
	if len(a) != len(b) {
		return false
	}
	for i, m := range a {
		if m.ID != b[i].ID || m.Name != b[i].Name || m.State != b[i].State {
			return false
		}
	}
	return true
}

func (m *dashboard) applyRemote(msg remoteListed) tea.Cmd {
	next := m.nextRemote
	m.nextRemote = nil
	m.remoteListing = next != nil
	if msg.err != nil || msg.generation != m.generation || !sameMachines(m.allMachines, msg.machines) {
		return next
	}
	end := 0
	for end < len(m.all) && m.all[end].Machine == "" {
		end++
	}
	rows := append(m.all[:end:end], msg.rows...)
	return tea.Batch(next, m.updateRows(rows, msg.machines, false))
}

func (m *dashboard) updateRows(rows []runner.Row, machines []runner.MachineStatus, resume bool) tea.Cmd {
	m.setMachines(machines)
	m.reconcile(rows)
	readID := m.readID
	m.setRows(rows)
	if !m.localActions() {
		m.confirm = ""
	}
	if resume || m.readID != readID {
		return m.readOutput()
	}
	return nil
}

func (m *dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		m.helpOffset = min(m.helpOffset, m.helpLimit())
		if m.showOutput {
			m.formatOutput()
			if m.paused && m.scroll == 0 && m.search.query == "" {
				m.paused = false
				return m, m.readOutput()
			}
		}
	case tea.KeyPressMsg:
		if m.prompt.field != "" && msg.Text != "" && msg.String() != "ctrl+c" {
			m.appendQuery(msg.Text)
			return m, nil
		}
		return m, m.key(msg.String())
	case tea.PasteMsg:
		if m.prompt.field != "" {
			m.appendQuery(singleLine(msg.Content))
		}
	case elapsedTick:
		m.ticking = false
		return m, m.clock()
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
		return m, tea.Batch(m.applyList(msg), m.clock())
	case remoteListed:
		return m, tea.Batch(m.applyRemote(msg), m.clock())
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
