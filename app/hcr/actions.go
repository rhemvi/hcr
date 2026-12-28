package main

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/rhemvi/hcr/business/runner"
)

type taskKey struct{ machine, root, id, instance string }

const stopping runner.Status = "Stopping"

type transition struct {
	previous runner.Row
	status   runner.Status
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
	if t.status == stopping {
		return !row.Live && !row.Pending || !row.SameRun(t.previous) || row.Address != t.previous.Address
	}
	if row.Status == runner.StatusNotStarted {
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

func (m *dashboard) localActions() bool {
	return (m.scope == allProjects || m.scope == localProject) && len(m.groups) > 0 &&
		m.groups[0].machine == "" && m.groups[0].root == m.service.Root() &&
		m.rows[m.selected].Machine == "" && m.filters == (cardFilters{})
}

func (m *dashboard) action(key string) tea.Cmd {
	if !m.connected || m.syncing {
		return nil
	}
	service, row := m.service, m.rows[m.selected]
	target := keyOf(row)
	var cmd tea.Cmd
	var action func(context.Context, runner.Row) (runner.Submission, error)
	var status runner.Status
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
		status = stopping
		cmd = func() tea.Msg { return changed{target: target, err: service.Stop(context.Background(), row)} }
	case key == "s" && row.CanStart():
		action, status = service.Start, runner.StatusStarting
	case key == "R" && row.CanRestart():
		action, status = service.Restart, runner.StatusStarting
	default:
		return nil
	}
	if status != "" {
		m.transitions[target] = transition{previous: row, status: status}
	}
	if action != nil {
		cmd = func() tea.Msg {
			receipt, err := action(context.Background(), row)
			return changed{target: target, err: err, notice: watchNotice(receipt)}
		}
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
