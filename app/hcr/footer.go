package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

func (m *dashboard) hints(row runner.Row, available bool, limit int) []string {
	keys := []string{"? help"}
	if available && row.Live && row.Address != "" {
		keys = append(keys, "a attach · Ctrl+] detach")
	}
	if m.showOutput {
		keys = append(keys, "Esc cards", "G tail", "/ search", "n/N matches")
	} else {
		keys = append(keys, "Enter logs", "/ search")
	}
	if available {
		if !m.showOutput {
			if row.Live || row.Pending {
				keys = append(keys, "s stop")
			} else if row.CanStart() {
				keys = append(keys, "s start")
			}
		}
		if !m.showOutput && row.CanRestart() {
			keys = append(keys, "R restart")
		}
		if row.CanCleanHistory() {
			keys = append(keys, "c clean history")
		}
	}
	keys = append(keys, "q quit")
	if m.showOutput {
		keys = append(keys, "↑↓/kj scroll", "g top")
	} else {
		keys = append(keys, "m machine", "p project", "←↓↑→/hjkl move")
		if m.connected && !m.syncing && m.localActions() {
			keys = append(keys, "d stop local project", "C clean project history")
		}
	}
	keys = append(keys, "r refresh")
	return hintLines(m.width, limit, keys...)
}

func hintLines(width, limit int, keys ...string) []string {
	const gap = "   "
	lines := make([]string, 0, limit)
	var line strings.Builder
	used := 0
	for _, key := range keys {
		size := ansi.StringWidth(key)
		if size > width {
			continue
		}
		if used > 0 && used+len(gap)+size > width {
			if len(lines)+1 == limit {
				continue
			}
			lines = append(lines, muted.Render(line.String()))
			line.Reset()
			used = 0
		}
		if used > 0 {
			line.WriteString(gap)
			used += len(gap)
		}
		line.WriteString(key)
		used += size
	}
	return append(lines, muted.Render(line.String()))
}

// Keep the grid stable across selections and give complete card rows priority over extra hints.
func (m *dashboard) cardFooterHeight() int {
	const header, minimum, maximum = 2, 3, 5
	space := m.height - header
	grid := len(m.groups) + len(m.bands)*cardHeight
	if grid > space-minimum {
		grid = 1 + max(1, (space-minimum-1)/cardHeight)*cardHeight
	}
	return max(minimum, min(maximum, space-grid))
}

func (m *dashboard) footer() []string {
	var lines []string
	switch {
	case m.listErr != nil:
		lines = append(lines, warning.Render("Disconnected · run hc server start"), singleLine(m.socket), singleLine(m.listErr.Error()))
	case m.syncing:
		lines = append(lines, accent.Render("Updating tasks…"))
	case m.notice != "":
		lines = append(lines, warning.Render(m.notice))
	}
	if len(m.rows) == 0 {
		return append(lines, hintLines(m.width, 1, "? help", "/ search", "m machine", "p project", "q quit", "r refresh")...)
	}
	row := m.rows[m.selected]
	transitioning := m.transitions[keyOf(row)].status != ""
	available := m.connected && !m.syncing && !transitioning
	if m.showOutput {
		if summary := outputSummary(row); !transitioning && summary != "" {
			lines = append(lines, strings.Split(ansi.Wordwrap(summary, max(1, m.width), ""), "\n")...)
		}
		budget := max(0, m.height-3)
		if len(lines) >= budget {
			return lines[:budget]
		}
		return append(lines, m.hints(row, available, min(2, budget-len(lines)))...)
	}
	count := fmt.Sprintf("%d / %d", m.selected+1, len(m.rows))
	if timing := m.elapsed(row); timing != "" && m.width >= len(timing)+len(count)+18 {
		count = timing + "   " + count
	}
	count = muted.Render(count)
	name := middle(singleLine(row.ID), max(3, m.width-ansi.StringWidth(count)-1))
	lines = append(lines, pair(accent.Render(name)+"  "+projectLocation(row), count, m.width))
	budget := m.cardFooterHeight()
	hints := m.hints(row, available, min(2, budget-2))
	slots := budget - len(hints)
	detail := singleLine(row.Detail)
	if transitioning {
		detail = ""
	}
	description := strings.TrimSpace(singleLine(row.Description))
	if description != "" && len(lines) < slots && (detail == "" || len(lines)+1 < slots) {
		lines = append(lines, description)
	}
	if detail != "" && len(lines) < slots {
		lines = append(lines, detail)
	}
	for len(lines) < slots {
		lines = append(lines, "")
	}
	return append(lines, hints...)
}
