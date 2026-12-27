package main

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
)

type reconnect struct{}

type taskEvent struct {
	ctx     context.Context
	changes <-chan struct{}
	err     error
}

func (event taskEvent) next() tea.Msg {
	select {
	case <-event.ctx.Done():
		return nil
	case <-event.changes:
		return event
	}
}

// Keep one pending refresh while Bubble Tea is busy or attached to a terminal.
func (m *dashboard) subscribe() tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelWatch = cancel
	changes := make(chan struct{}, 1)
	service := m.service
	watch := func() tea.Msg {
		err := service.Watch(ctx, func() {
			select {
			case changes <- struct{}{}:
			default:
			}
		})
		return taskEvent{ctx: ctx, err: err}
	}
	return tea.Batch(watch, taskEvent{ctx: ctx, changes: changes}.next)
}

func (m *dashboard) disconnect(err error) tea.Cmd {
	m.cancelWatch()
	m.cancelWatch = nil
	m.watchCtx = nil
	m.generation++
	m.nextRemote = nil
	m.confirm = ""
	m.connected = false
	m.listErr = err
	m.stopRead()
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return reconnect{} })
}
