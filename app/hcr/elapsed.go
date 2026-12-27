package main

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/rhemvi/hcr/business/runner"
)

type elapsedTick struct{}

func (m *dashboard) clock() tea.Cmd {
	if m.ticking || !m.connected || !slices.ContainsFunc(m.all, func(row runner.Row) bool {
		return row.Live && row.CreatedMS != 0
	}) {
		return nil
	}
	m.ticking = true
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return elapsedTick{} })
}

func (m *dashboard) elapsed(row runner.Row) string {
	if !m.connected || row.CreatedMS == 0 || m.transitions[keyOf(row)].status != "" {
		return ""
	}
	end, label := row.FinishedMS, "duration "
	if row.Live {
		end, label = uint64(time.Now().UnixMilli()), "up "
	}
	if end < row.CreatedMS {
		return ""
	}
	elapsed := time.UnixMilli(int64(end)).Sub(time.UnixMilli(int64(row.CreatedMS)))
	if row.Live || elapsed >= time.Second {
		elapsed = elapsed.Truncate(time.Second)
	}
	return label + elapsed.String()
}

func (m *dashboard) cardDescription(row runner.Row, width int) string {
	description := singleLine(row.Description)
	if timing := m.elapsed(row); timing != "" {
		return pair(description, muted.Render(timing), width)
	}
	return description
}
