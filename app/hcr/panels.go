package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var shortcuts = []string{
	"Cards",
	"  Arrows / hjkl    Move selection",
	"  Tab / Shift+Tab  Switch views",
	"  PgUp / PgDn      Page through machines in Remote",
	"  Enter            Open logs",
	"  /                Find task by name or description",
	"  m / p            Filter machine (local or name) / project path",
	"  Esc              Clear all card filters",
	"  s                Start local or registered task / stop run",
	"  R                Restart selected task",
	"Current project in All or Project (local, unfiltered)",
	"  d                Stop project after confirmation",
	"  C                Clear finished history after confirmation",
	"Logs",
	"  ↑↓ / kj          Scroll up to pause, down to follow",
	"  g / Home         Top",
	"  /                Search log text",
	"  n / N            Next / previous match",
	"  G / End          Clear search and resume following",
	"  Esc / Enter      Return to cards",
	"Cards and logs",
	"  Enter / Esc      Apply / cancel search (Ctrl+U clears text)",
	"  a                Attach to live terminal",
	"  Ctrl+]           Detach without stopping",
	"  c                Clear selected task history immediately",
	"  r                Refresh",
	"  q / Ctrl+C       Quit dashboard and leave tasks running",
	"  ?                Toggle help",
}

func (m *dashboard) helpLines() []string {
	if m.width >= 64 {
		return shortcuts
	}
	return strings.Split(ansi.Wrap(strings.Join(shortcuts, "\n"), max(1, m.width), ""), "\n")
}

func (m *dashboard) helpLimit() int {
	return max(0, len(m.helpLines())-max(1, m.height-2))
}

func (m *dashboard) helpPanel() []string {
	body := m.helpLines()
	end := min(len(body), m.helpOffset+max(1, m.height-2))
	lines := []string{accent.Render("Keyboard shortcuts")}
	for _, line := range body[m.helpOffset:end] {
		if !strings.HasPrefix(line, " ") {
			line = strong.Render(line)
		}
		lines = append(lines, line)
	}
	return append(lines, hintLines(m.width, 1, "Esc close", "↑↓ scroll")...)
}

func (m *dashboard) canConfirm() bool {
	return m.width >= 28 && m.height >= 7
}

func (m *dashboard) confirmationPanel(backdrop string) string {
	group := m.groups[0]
	root := singleLine(group.root)
	width := min(m.width-4, max(44, ansi.StringWidth(root)))
	title, verb := "Stop local project?", "stop"
	detail := "Delete logs and results"
	if m.confirm == "C" {
		title, verb = "Clear local history?", "clear"
	} else {
		detail = fmt.Sprintf("%d running · %d pending", group.live, group.pending)
		if ansi.StringWidth(detail) > width {
			detail = fmt.Sprintf("%d active tasks", group.live+group.pending)
		}
	}
	lines := []string{warning.Bold(true).Render(title), middle(root, width), detail}
	if m.confirm == "d" {
		for _, row := range m.rows[group.first:group.end] {
			if !row.Live && !row.Pending {
				continue
			}
			remaining := group.live + group.pending - (len(lines) - 3)
			if len(lines) >= m.height-4 && remaining > 1 {
				lines = append(lines, fmt.Sprintf("… %d more", remaining))
				break
			}
			lines = append(lines, "  "+middle(singleLine(row.ID), width-2))
		}
	}
	if len(lines)+4 <= m.height {
		lines = append(lines, "")
	}
	lines = append(lines, accent.Render("Esc cancel   Enter "+verb))
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(warning.GetForeground()).
		Padding(0, 1).Width(width + 4)
	dialog := lipgloss.NewLayer(box.Render(strings.Join(lines, "\n")))
	dialog.X((m.width - dialog.Width()) / 2).Y((m.height - dialog.Height()) / 2).Z(1)
	return lipgloss.NewCompositor(lipgloss.NewLayer(border.Render(ansi.Strip(backdrop))), dialog).Render()
}
