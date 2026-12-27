package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

func (m *dashboard) columns() int {
	return max(1, min(len(m.rows), (m.width+1)/28))
}

func (m *dashboard) status(row runner.Row) (string, string, lipgloss.Style) {
	if !m.connected {
		if m.listErr != nil {
			return muted.Render("○"), warning.Render("Stale"), border
		}
		return muted.Render("○"), "Checking…", border
	}
	light := "○"
	if row.Live {
		light = "●"
	}
	status := m.transitions[keyOf(row)].status
	if status == "" {
		status = row.Status
	}
	style := muted
	switch status {
	case runner.StatusRunning, runner.StatusReady, runner.StatusCompleted, runner.StatusUpToDate:
		style = good
	case runner.StatusStarting, stopping:
		style = changing
	case runner.StatusWaiting:
		style = accent
	case runner.StatusFailed, runner.StatusTimedOut, runner.StatusBlocked:
		style = failed
	}
	return style.Render(light), style.Render(singleLine(string(status))), style
}

func (m *dashboard) card(row runner.Row, width int, focused bool) [cardHeight]string {
	light, status, frame := m.status(row)
	label := strong
	corner, edge, end := "╭", "─", "╮"
	if focused {
		label = accent
		corner, edge, end = "┏", "━", "┓"
	}
	location := singleLine(filepath.Base(row.Root))
	if row.Machine == "" && row.Root == m.service.Root() {
		location = "here · " + location
	}
	inside := width - 4
	line := func(text string) string {
		text = fit(text, inside)
		side := "│"
		if focused {
			side = "┃"
		}
		return frame.Render(side) + " " + text + strings.Repeat(" ", inside-ansi.StringWidth(text)) + " " + frame.Render(side)
	}
	base := "╰" + strings.Repeat("─", width-2) + "╯"
	if focused {
		base = "┗" + strings.Repeat("━", width-2) + "┛"
	}
	return [cardHeight]string{
		frame.Render(corner + strings.Repeat(edge, width-2) + end),
		line(pair(light+" "+label.Render(middle(singleLine(row.ID), inside-3-ansi.StringWidth(status))), status, inside)),
		line(muted.Render(pair(location, singleLine(row.ControlAddress()), inside))),
		line(m.cardDescription(row, inside)),
		frame.Render(base),
	}
}

var tabWidth = ansi.StringWidth(strings.Join(scopeNames[:], "  ")) + 2

func (m *dashboard) tabs() string {
	const hint = "    Tab switch"
	if m.width < tabWidth {
		return accent.Render(scopeNames[m.scope]) + muted.Render("  Tab")
	}
	var tabs strings.Builder
	for i, name := range scopeNames {
		if i != 0 {
			tabs.WriteString("  ")
		}
		if scope(i) == m.scope {
			tabs.WriteString(accent.Render("[" + name + "]"))
		} else {
			tabs.WriteString(muted.Render(name))
		}
	}
	if m.width >= tabWidth+len(hint) {
		tabs.WriteString(muted.Render(hint))
	}
	return tabs.String()
}

func (m *dashboard) projectTitle(group projectGroup, firstOther bool) string {
	name := singleLine(filepath.Base(group.root))
	title := name + "  " + muted.Render(singleLine(group.root))
	if group.machine != "" {
		title = singleLine(group.machine) + " · " + title
	} else if group.root == m.service.Root() {
		if m.scope == localActive {
			title = name + "  " + muted.Render("here")
		} else {
			title = "Current project · " + name
		}
	} else if m.scope == allProjects && firstOther {
		title = "Other projects · " + name
	}
	count := ""
	if m.connected {
		if group.live > 0 {
			count = good.Render(fmt.Sprintf("● %d running", group.live))
		}
		if group.pending > 0 {
			count += accent.Render(fmt.Sprintf("  %d pending", group.pending))
		}
	}
	return pair(strong.Render(title), count, m.width)
}

func (m *dashboard) grid(height int) []string {
	if len(m.rows) == 0 {
		if !m.connected {
			return nil
		}
		if m.filters != (cardFilters{}) {
			return []string{"No matching tasks. Esc clears filters."}
		}
		switch m.scope {
		case localProject:
			return []string{"No tasks in this project.", muted.Render("Open HCR in a directory with a Taskfile.")}
		case localActive:
			return []string{"No running or pending tasks on this PC."}
		case remoteProjects:
			return []string{"No running or pending tasks on remote machines."}
		default:
			return []string{strong.Render("No running HCR tasks."), muted.Render("Open HCR in a project with a Taskfile to start tasks.")}
		}
	}
	if height <= cardHeight || m.width < 20 {
		row := m.rows[m.selected]
		light, status, _ := m.status(row)
		return []string{light + " " + accent.Render(middle(singleLine(row.ID), max(3, m.width-4-ansi.StringWidth(status)))) + "  " + status}
	}
	cols := m.columns()
	width := min(42, (m.width-cols+1)/cols)
	first := m.selectedBand()
	used := cardHeight + 1
	for first > 0 {
		used += cardHeight
		if m.bands[first-1].group != m.bands[first].group {
			used++
		}
		if used > height {
			break
		}
		first--
	}
	lines := make([]string, 0, height)
	firstOther := true
	for i := first; i < len(m.bands); i++ {
		row := m.bands[i]
		if len(lines) == height {
			break
		}
		if i == first || row.group != m.bands[i-1].group {
			group := m.groups[row.group]
			lines = append(lines, m.projectTitle(group, firstOther))
			if group.machine != "" || group.root != m.service.Root() {
				firstOther = false
			}
		}
		if len(lines)+cardHeight > height {
			break
		}
		var band [cardHeight]strings.Builder
		for i := row.first; i < row.end; i++ {
			card := m.card(m.rows[i], width, i == m.selected)
			for j, part := range card {
				if i > row.first {
					band[j].WriteByte(' ')
				}
				band[j].WriteString(part)
			}
		}
		for i := range band {
			lines = append(lines, band[i].String())
		}
	}
	return lines
}
