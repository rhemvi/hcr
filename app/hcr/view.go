package main

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

var (
	accent   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))
	muted    = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	good     = lipgloss.NewStyle().Foreground(lipgloss.Color("78"))
	warning  = lipgloss.NewStyle().Foreground(lipgloss.Color("215"))
	changing = lipgloss.NewStyle().Foreground(lipgloss.Color("220"))
	failed   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	strong   = lipgloss.NewStyle().Bold(true)
	border   = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
)

func clean(text string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, ansi.Strip(text))
}

func singleLine(text string) string {
	text = strings.ReplaceAll(clean(text), "\n", " ")
	return strings.ReplaceAll(text, "\t", " ")
}

func fit(text string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(text, width, "…")
}

func middle(text string, width int) string {
	size := ansi.StringWidth(text)
	if size <= width || width < 3 {
		return fit(text, width)
	}
	suffix := ansi.Cut(text, size-width/2, size)
	return ansi.Cut(text, 0, width-1-ansi.StringWidth(suffix)) + "…" + suffix
}

func pair(left, right string, width int) string {
	if width <= 0 {
		return ""
	}
	space := width - ansi.StringWidth(right)
	if space < 5 {
		right = ""
		space = width
	}
	left = fit(left, space-1)
	return left + strings.Repeat(" ", space-ansi.StringWidth(left)) + right
}

func projectLocation(row runner.Row) string {
	if row.Machine != "" {
		return singleLine(row.Machine + " · " + row.Root)
	}
	return singleLine(row.Root)
}

func (m *dashboard) header() string {
	if m.prompt.field != "" {
		return m.promptLine()
	}
	if m.showOutput {
		row := m.rows[m.selected]
		light, status, _ := m.status(row)
		if m.search.query != "" {
			return m.search.header(m.width)
		}
		if timing := m.elapsed(row); timing != "" && m.width >= len(timing)+ansi.StringWidth(status)+20 {
			status += muted.Render("  " + timing)
		}
		return pair(accent.Render("HCR")+"  "+projectLocation(row), light+" "+status, m.width)
	}
	state := "Connecting…"
	if m.connected {
		live := 0
		for _, group := range m.groups {
			live += group.live
		}
		state = good.Render(fmt.Sprintf("● %d live", live))
		if m.remoteIssue != "" && m.scope == allProjects {
			state = warning.Render(fit(singleLine(m.remoteIssue), max(1, m.width/2))) + "  " + state
		}
	} else if m.listErr != nil {
		state = warning.Render("Disconnected · stale")
	}
	if m.filters != (cardFilters{}) {
		return pair(accent.Render(m.filters.label()), muted.Render("Esc clear"), m.width)
	}
	location := singleLine(m.service.Root())
	if m.scope == remoteProjects {
		location = "Remote machines"
	}
	return pair(accent.Render("HCR")+"  "+location, state, m.width)
}

const cardHeight = 5

func (m *dashboard) View() tea.View {
	view := tea.View{AltScreen: true}
	if m.width <= 0 || m.height <= 0 {
		return view
	}
	if m.help || m.confirm != "" && !m.canConfirm() {
		panel := []string{"Esc cancel", "Enlarge terminal"}
		if m.help {
			panel = m.helpPanel()
		}
		panel = panel[:min(len(panel), m.height)]
		for i, line := range panel {
			panel[i] = fit(line, m.width)
		}
		view.SetContent(strings.Join(panel, "\n"))
		return view
	}
	footer := m.footer()
	lines := []string{m.header()}
	if !m.showOutput {
		lines = append(lines, m.tabs())
	}
	height := max(1, m.height-len(footer)-len(lines))
	var body []string
	if m.showOutput {
		body = m.outputLines(height)
	} else {
		machines := m.machineLines(height)
		lines = append(lines, machines...)
		height -= len(machines)
		body = m.grid(height)
	}
	lines = append(lines, body[:min(len(body), height)]...)
	if m.confirm != "" {
		view.SetContent(m.confirmationPanel(strings.Join(lines, "\n")))
		return view
	}
	for len(lines)+len(footer) < m.height {
		lines = append(lines, "")
	}
	lines = append(lines, footer...)
	lines = lines[:min(len(lines), m.height)]
	for i, line := range lines {
		lines[i] = fit(line, m.width)
	}
	view.SetContent(strings.Join(lines, "\n"))
	return view
}
