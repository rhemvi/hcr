package dashboard

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/rhemvi/hcr/business/runner"
)

type Service interface {
	Root() string
	Commands() []runner.Row
	List(context.Context) ([]runner.Row, error)
	Start(context.Context, runner.Row) error
	Stop(context.Context, runner.Row) error
	Restart(context.Context, runner.Row) error
	Down(context.Context) error
	Read(context.Context, runner.Row) (string, error)
	Attach(context.Context, runner.Row, *os.File, io.Writer) error
}

type Model struct {
	service       Service
	ctx           context.Context
	cancel        context.CancelFunc
	socket        string
	rows          []runner.Row
	selected      int
	width, height int

	connected  bool
	listErr    error
	listing    bool
	generation uint64
	pollID     uint64
	pending    bool
	syncing    bool
	notice     string

	showOutput bool
	cancelRead context.CancelFunc
	logs       []string
	scroll     int
}

type poll uint64

type listed struct {
	generation uint64
	rows       []runner.Row
	err        error
}

type output struct {
	ctx  context.Context
	text string
	err  error
}

type changed struct{ err error }

func New(service Service, socket string) *Model {
	ctx, cancel := context.WithCancel(context.Background())
	return &Model{service: service, ctx: ctx, cancel: cancel, socket: socket, rows: service.Commands()}
}

func (m *Model) Init() tea.Cmd {
	return m.refresh()
}

func (m *Model) refresh() tea.Cmd {
	if m.listing || m.pending || m.ctx.Err() != nil {
		return nil
	}
	m.listing = true
	m.pollID++
	service, ctx, generation := m.service, m.ctx, m.generation
	return func() tea.Msg {
		rows, err := service.List(ctx)
		return listed{generation, rows, err}
	}
}

func (m *Model) applyList(msg listed) tea.Cmd {
	m.listing = false
	if msg.generation != m.generation {
		return m.refresh()
	}
	id := m.pollID
	next := tea.Tick(time.Second, func(time.Time) tea.Msg { return poll(id) })
	m.syncing = false
	m.listErr = msg.err
	m.connected = msg.err == nil
	if !m.connected {
		m.stopRead()
		return next
	}
	if len(m.rows) > 0 {
		previous := m.rows[m.selected]
		found := false
		for i, row := range msg.rows {
			if row.Root == previous.Root && row.ID == previous.ID {
				m.selected = i
				found = true
				if row.Address != previous.Address {
					m.resetLogs()
				}
				break
			}
		}
		if !found {
			m.selected = max(0, min(m.selected, len(msg.rows)-1))
			m.showOutput = false
			m.resetLogs()
		}
	}
	m.rows = msg.rows
	return tea.Batch(next, m.readOutput())
}

func (m *Model) stopRead() {
	if m.cancelRead != nil {
		m.cancelRead()
		m.cancelRead = nil
	}
}

func (m *Model) resetLogs() {
	m.logs = nil
	m.scroll = 0
	m.stopRead()
}

func (m *Model) readOutput() tea.Cmd {
	if !m.showOutput || !m.connected || m.cancelRead != nil || m.syncing {
		return nil
	}
	row := m.rows[m.selected]
	if row.Address == "" {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelRead = cancel
	service := m.service
	return func() tea.Msg {
		text, err := service.Read(ctx, row)
		return output{ctx, text, err}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	case poll:
		if uint64(msg) == m.pollID {
			return m, m.refresh()
		}
	case listed:
		return m, m.applyList(msg)
	case output:
		if msg.ctx.Err() == nil {
			m.stopRead()
			text := strings.TrimRight(clean(msg.text), "\n")
			if msg.err != nil {
				text = "Cannot read output: " + singleLine(msg.err.Error())
			} else if text == "" {
				text = "No output yet."
			}
			m.logs = strings.Split(text, "\n")
		}
	case changed:
		m.pending = false
		if m.ctx.Err() != nil {
			return m, tea.Quit
		}
		if msg.err != nil {
			m.notice = singleLine(msg.err.Error())
		}
		return m, m.refresh()
	}
	return m, nil
}

func (m *Model) key(key string) tea.Cmd {
	switch key {
	case "q", "ctrl+c":
		m.cancel()
		if m.pending {
			return nil
		}
		return tea.Quit
	case "r":
		m.notice = ""
		return m.refresh()
	}
	if len(m.rows) == 0 || m.ctx.Err() != nil {
		return nil
	}
	if key == "a" {
		return m.action(key)
	}
	if m.showOutput {
		switch key {
		case "esc", "enter":
			m.showOutput = false
			m.resetLogs()
		case "k", "up":
			m.scroll = min(m.scroll+1, max(0, len(m.logs)-m.outputHeight()))
		case "j", "down":
			m.scroll = max(0, m.scroll-1)
		case "G", "end":
			m.scroll = 0
		}
		return nil
	}
	columns := m.columns()
	switch key {
	case "left", "h":
		if m.selected%columns > 0 {
			m.selected--
		}
	case "right", "l":
		if m.selected%columns < columns-1 && m.selected+1 < len(m.rows) {
			m.selected++
		}
	case "up", "k":
		if m.selected >= columns {
			m.selected -= columns
		}
	case "down", "j":
		if (m.selected/columns+1)*columns < len(m.rows) {
			m.selected = min(m.selected+columns, len(m.rows)-1)
		}
	case "enter":
		m.showOutput = true
		return m.readOutput()
	case "s", "R", "d":
		return m.action(key)
	}
	return nil
}

func (m *Model) hasProject() bool {
	root := m.service.Root()
	for _, row := range m.rows {
		if row.Root == root {
			return true
		}
	}
	return false
}

func (m *Model) action(key string) tea.Cmd {
	if !m.connected || m.syncing {
		return nil
	}
	service, row := m.service, m.rows[m.selected]
	var cmd tea.Cmd
	switch {
	case key == "a" && row.Live && row.Address != "":
		cmd = tea.Exec(&attachment{ctx: m.ctx, service: service, row: row}, func(err error) tea.Msg { return changed{err} })
	case key == "d" && m.hasProject():
		cmd = func() tea.Msg { return changed{service.Down(context.Background())} }
	case key == "s" && (row.Live || row.Pending):
		cmd = func() tea.Msg { return changed{service.Stop(context.Background(), row)} }
	case key == "s" && row.Local:
		cmd = func() tea.Msg { return changed{service.Start(context.Background(), row)} }
	case key == "R" && row.Local:
		cmd = func() tea.Msg { return changed{service.Restart(context.Background(), row)} }
	default:
		return nil
	}
	m.stopRead()
	m.notice = ""
	m.generation++
	m.pending = true
	m.syncing = true
	return cmd
}

type attachment struct {
	ctx     context.Context
	service Service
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
