package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

var shortcuts = []string{
	"Cards",
	"  Arrows / hjkl    Move selection",
	"  Tab / Shift+Tab  Switch views",
	"  Enter            Open logs",
	"  s                Start local task or stop selected run",
	"  R                Restart local task",
	"Local project in All or Local, regardless of selection",
	"  d                Stop project after confirmation",
	"  C                Clear finished history after confirmation",
	"Logs",
	"  ↑↓ / kj          Scroll up to pause, down to follow",
	"  g / Home         Top",
	"  G / End          Resume following",
	"  Esc / Enter      Return to cards",
	"Cards and logs",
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
	return append(lines, hintLine(m.width, "Esc close", "↑↓ scroll"))
}

func (m *dashboard) canConfirm() bool {
	return m.width >= 24 && m.height >= 5
}

func (m *dashboard) confirmationPanel() []string {
	if !m.canConfirm() {
		return []string{"Esc cancel", "Enlarge terminal"}
	}
	group := m.groups[0]
	title, verb := "Stop local project?", "stop"
	detail := fmt.Sprintf("%d running · %d pending", group.live, group.pending)
	if m.confirm == "C" {
		title, verb = "Clear local history?", "clear"
		detail = "Delete logs and results"
	}
	lines := []string{warning.Render(title), middle(singleLine(group.root), m.width), detail}
	if m.confirm == "d" {
		for _, row := range m.rows[group.first:group.end] {
			if !row.Live && !row.Pending {
				continue
			}
			remaining := group.live + group.pending - (len(lines) - 3)
			if len(lines) >= m.height-2 && remaining > 1 {
				lines = append(lines, fmt.Sprintf("… %d more", remaining))
				break
			}
			lines = append(lines, "  "+middle(singleLine(row.ID), m.width-2))
		}
	}
	return append(lines, accent.Render("Esc cancel   Enter "+verb))
}
