package dashboard

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

var (
	accent  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))
	muted   = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	good    = lipgloss.NewStyle().Foreground(lipgloss.Color("78"))
	warning = lipgloss.NewStyle().Foreground(lipgloss.Color("215"))
	strong  = lipgloss.NewStyle().Bold(true)
	border  = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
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

func (m *Model) header() string {
	state := "Connecting…"
	if m.connected {
		live := 0
		for _, row := range m.rows {
			if row.Live {
				live++
			}
		}
		state = good.Render(fmt.Sprintf("● %d live", live))
	} else if m.listErr != nil {
		state = warning.Render("Disconnected · stale")
	}
	return pair(accent.Render("HCR")+"  "+singleLine(m.service.Root()), state, m.width)
}

const cardHeight = 5

func (m *Model) columns() int {
	return max(1, min(len(m.rows), (m.width+1)/28))
}

func (m *Model) status(row runner.Row) (string, string) {
	if !m.connected {
		if m.listErr != nil {
			return muted.Render("○"), warning.Render("Stale")
		}
		return muted.Render("○"), "Checking…"
	}
	light := "○"
	if row.Live {
		light = "●"
	}
	style := muted
	switch row.Status {
	case "Running", "Ready", "Completed":
		style = good
	case "Starting", "Waiting":
		style = accent
	case "Failed", "Timed out", "Blocked":
		style = warning
	}
	return style.Render(light), style.Render(singleLine(row.Status))
}

func (m *Model) card(row runner.Row, width int, focused bool) [cardHeight]string {
	frame := border
	label := strong
	corner, edge, end := "╭", "─", "╮"
	if focused {
		frame = accent
		label = accent
		corner, edge, end = "┏", "━", "┓"
	}
	light, status := m.status(row)
	location := singleLine(filepath.Base(row.Root))
	if row.Root == m.service.Root() {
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
		line(pair(light+" "+label.Render(singleLine(row.ID)), status, inside)),
		line(muted.Render(pair(location, singleLine(row.Address), inside))),
		line(singleLine(row.Description)),
		frame.Render(base),
	}
}

func (m *Model) grid(height int) []string {
	if len(m.rows) == 0 {
		if !m.connected {
			return nil
		}
		return []string{strong.Render("No running HCR tasks."), muted.Render("Open HCR in a project with a Taskfile to start tasks.")}
	}
	if height < cardHeight || m.width < 20 {
		row := m.rows[m.selected]
		light, status := m.status(row)
		return []string{light + " " + accent.Render(singleLine(row.ID)) + "  " + status, singleLine(row.Description)}
	}
	cols := m.columns()
	width := min(42, (m.width-cols+1)/cols)
	visible := height / cardHeight
	first := max(0, m.selected/cols-visible+1) * cols
	last := min(len(m.rows), first+visible*cols)
	lines := make([]string, 0, height)
	for start := first; start < last; start += cols {
		var band [cardHeight]strings.Builder
		for i := start; i < min(start+cols, last); i++ {
			card := m.card(m.rows[i], width, i == m.selected)
			for j, part := range card {
				if i > start {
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

func (m *Model) footer() []string {
	var lines []string
	switch {
	case m.listErr != nil:
		lines = append(lines, warning.Render("Disconnected · run hc server start"), singleLine(m.socket), singleLine(m.listErr.Error()))
	case m.syncing:
		lines = append(lines, accent.Render("Updating tasks…"))
	case m.notice != "":
		lines = append(lines, warning.Render(m.notice))
	}
	keys := ""
	if len(m.rows) > 0 {
		row := m.rows[m.selected]
		if m.showOutput {
			keys = "Esc cards   ↑↓/kj scroll   G tail   "
		} else {
			lines = append(lines, pair(accent.Render(singleLine(row.ID))+"  "+singleLine(row.Root), muted.Render(fmt.Sprintf("%d / %d", m.selected+1, len(m.rows))), m.width))
			keys = "←↓↑→ / hjkl move   Enter logs   "
		}
		if row.Detail != "" {
			lines = append(lines, singleLine(row.Detail))
		}
		if m.connected && !m.syncing {
			if row.Live && row.Address != "" {
				keys += "a attach   "
			}
			if !m.showOutput {
				if row.Live || row.Pending {
					keys += "s stop   "
				} else if row.Local {
					keys += "s start   "
				}
				if row.Local {
					keys += "R restart   "
				}
				if m.hasProject() {
					keys += "d down here   "
				}
			}
		}
	}
	keys += "r refresh   q quit"
	return append(lines, strings.Split(ansi.Wordwrap(muted.Render(keys), max(1, m.width), ""), "\n")...)
}

func (m *Model) outputHeight() int {
	return max(1, m.height-len(m.footer())-2)
}

func (m *Model) outputLines(height int) []string {
	row := m.rows[m.selected]
	_, status := m.status(row)
	lines := []string{pair(accent.Render(singleLine(row.ID))+"  "+singleLine(row.Root), status+"  "+singleLine(row.Address), m.width)}
	if row.Address == "" {
		return append(lines, "No terminal output. Press Esc to return to cards.")
	}
	if len(m.logs) == 0 {
		return append(lines, "Loading output…")
	}
	count := max(0, height-1)
	end := len(m.logs) - min(m.scroll, max(0, len(m.logs)-count))
	for _, line := range m.logs[max(0, end-count):end] {
		lines = append(lines, strings.ReplaceAll(line, "\t", "    "))
	}
	return lines
}

func (m *Model) View() tea.View {
	view := tea.View{AltScreen: true}
	if m.width <= 0 || m.height <= 0 {
		return view
	}
	footer := m.footer()
	lines := []string{m.header()}
	height := max(1, m.height-len(footer)-1)
	var body []string
	if m.showOutput {
		body = m.outputLines(height)
	} else {
		body = m.grid(height)
	}
	lines = append(lines, body[:min(len(body), height)]...)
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
