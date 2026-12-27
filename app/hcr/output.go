package main

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/rhemvi/hcr/business/runner"
)

type outputTick uint64

type output struct {
	ctx    context.Context
	steps  []runner.Step
	stream *observation
	styled string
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
	m.search = logSearch{}
	if m.prompt.field == logField {
		m.prompt = searchPrompt{}
	}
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
