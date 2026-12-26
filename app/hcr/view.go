package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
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
	if m.showOutput {
		row := m.rows[m.selected]
		light, status, _ := m.status(row)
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
	location := singleLine(m.service.Root())
	if m.scope == remoteActive {
		location = "Remote machines"
	}
	return pair(accent.Render("HCR")+"  "+location, state, m.width)
}

const cardHeight = 5

func (m *dashboard) setMachines(machines []runner.MachineStatus) {
	m.machines = machines
	m.connectedCount = 0
	m.remoteIssue = ""
	var problem runner.MachineStatus
	issues := 0
	for _, machine := range machines {
		if machine.State == "connected" {
			m.connectedCount++
		}
		if !machine.Available() {
			problem = machine
			issues++
		}
	}
	if issues == 1 {
		m.remoteIssue = problem.Name + " " + machineStateLabel(problem)
	} else if issues > 1 {
		m.remoteIssue = fmt.Sprintf("%d remotes unavailable", issues)
	}
}

func machineStateLabel(machine runner.MachineStatus) string {
	if machine.Partial {
		return "progress unavailable"
	}
	return machine.State
}

func (m *dashboard) machinePageSize(height int) int {
	if !m.connected || m.scope != remoteActive || len(m.machines) == 0 {
		return 0
	}
	reserved := 1
	if len(m.rows) > 0 && height >= cardHeight+3 {
		reserved = cardHeight + 1
	}
	return max(0, min(5, height-reserved-1, len(m.machines)))
}

func (m *dashboard) machineLines(height int) []string {
	size := m.machinePageSize(height)
	if size == 0 {
		return nil
	}
	total := len(m.machines)
	start := min(m.machinePage, (total-1)/size) * size
	end := min(start+size, total)
	title := strong.Render("Machines") + muted.Render(fmt.Sprintf("  %d of %d connected", m.connectedCount, total))
	paging := ""
	if total > size {
		paging = fmt.Sprintf("%d–%d/%d", start+1, end, total)
		if m.width >= 52 {
			paging = "PgUp/PgDn  " + paging
		}
	}
	lines := make([]string, 1, size+1)
	lines[0] = pair(title, muted.Render(paging), m.width)
	for _, machine := range m.machines[start:end] {
		name := singleLine(machine.Name)
		state := singleLine(machineStateLabel(machine))
		light, label := warning.Render("○"), warning.Render(state)
		activity := ""
		if machine.Available() {
			light, label = good.Render("●"), good.Render(state)
			if machine.Live > 0 {
				activity = fmt.Sprintf("%d running", machine.Live)
			}
			if machine.Pending > 0 {
				if activity != "" {
					activity += " · "
				}
				activity += fmt.Sprintf("%d pending", machine.Pending)
			}
			if activity == "" {
				activity = "Idle"
			}
		}
		if m.width < 52 {
			lines = append(lines, pair(light+" "+name, label, m.width))
			continue
		}
		column := min(30, m.width/3)
		name = middle(name, column-1)
		left := light + " " + name + strings.Repeat(" ", column-ansi.StringWidth(name)) + label
		lines = append(lines, pair(left, muted.Render(activity), m.width))
	}
	return lines
}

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
	case "Running", "Ready", "Completed", "Up to date":
		style = good
	case "Starting", "Stopping":
		style = changing
	case "Waiting":
		style = accent
	case "Failed", "Timed out", "Blocked":
		style = failed
	}
	return style.Render(light), style.Render(singleLine(status)), style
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
		line(singleLine(row.Description)),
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
		switch m.scope {
		case localProject:
			return []string{"No tasks in this project.", muted.Render("Open HCR in a directory with a Taskfile.")}
		case localActive:
			return []string{"No running or pending tasks on this PC."}
		case remoteActive:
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

func (m *dashboard) hints(row runner.Row, available bool, limit int) []string {
	keys := []string{"? help"}
	if available && row.Live && row.Address != "" {
		keys = append(keys, "a attach · Ctrl+] detach")
	}
	if m.showOutput {
		keys = append(keys, "Esc cards", "G tail")
	} else {
		keys = append(keys, "Enter logs")
	}
	if available {
		if !m.showOutput {
			if row.Live || row.Pending {
				keys = append(keys, "s stop")
			} else if row.Local {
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
		keys = append(keys, "←↓↑→/hjkl move")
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
		return append(lines, hintLines(m.width, 1, "? help", "q quit", "r refresh")...)
	}
	row := m.rows[m.selected]
	transitioning := m.transitions[keyOf(row)].status != ""
	available := m.connected && !m.syncing && !transitioning
	if m.showOutput {
		if summary := outputSummary(row); !transitioning && summary != "" {
			lines = append(lines, strings.Split(ansi.Wordwrap(summary, max(1, m.width), ""), "\n")...)
		}
		limit := max(1, min(2, m.height-len(lines)-3))
		return append(lines, m.hints(row, available, limit)...)
	}
	count := muted.Render(fmt.Sprintf("%d / %d", m.selected+1, len(m.rows)))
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

func outputSummary(row runner.Row) string {
	if row.Status == "Up to date" {
		return ""
	}
	detail := singleLine(row.Detail)
	var result string
	style := failed
	switch row.Status {
	case "Completed":
		result, style = "✓ Task completed successfully", good
	case "Ready":
		result, style = "✓ Readiness check passed", good
	case "Failed":
		result = "✗ Task failed"
		if detail == "Task failed" {
			detail = ""
		}
	case "Timed out":
		result = "✗ Timed out"
	case "Blocked":
		result = "Task could not start"
	case "Stopped":
		result, style = "Task stopped", muted
	default:
		return detail
	}
	if detail != "" {
		result += " · " + detail
	}
	return style.Render(result)
}

// Keep each wrapped row self-contained when scrolling hides the start of a color span.
func appendStyledRows(lines []string, text string, width int) []string {
	var style uv.Style
	parser := ansi.GetParser()
	defer ansi.PutParser(parser)
	parser.SetHandler(ansi.Handler{HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
		if cmd == 'm' {
			uv.ReadStyle(params, &style)
		}
	}})
	defer parser.SetHandler(ansi.Handler{})
	for line := range strings.SplitSeq(text, "\n") {
		if ansi.StringWidth(line) <= width {
			lines = append(lines, line)
			continue
		}
		for part := range strings.SplitSeq(ansi.Hardwrap(line, width, true), "\n") {
			if !style.IsZero() {
				part = style.String() + part
			}
			parser.Parse([]byte(part))
			if !style.IsZero() {
				part += ansi.ResetStyle
			}
			lines = append(lines, part)
		}
	}
	return lines
}

func (m *dashboard) formatOutput() {
	m.logs = nil
	width := max(1, m.width)
	for index, step := range m.steps {
		title := strings.ReplaceAll(clean(step.Announcement), "\t", "    ")
		if title != "" || step.Ignored {
			state := singleLine(step.Address)
			switch step.Status {
			case "Completed":
				state += good.Render("  ✓")
			case "Running":
				state += good.Render("  ●")
			case "Failed":
				detail := singleLine(step.Detail)
				if step.Ignored {
					detail += " · error ignored"
				}
				state += failed.Render("  ✗ " + detail)
			case "Stopped":
				state += muted.Render("  ✗ " + singleLine(step.Detail))
			}
			parts := strings.Split(ansi.Hardwrap(title, width, true), "\n")
			for i, part := range parts {
				line := good.Render(part)
				if i == 0 && state != "" {
					if title == "" {
						line = state
					} else if ansi.StringWidth(part)+ansi.StringWidth(state)+2 <= width {
						line = pair(line, state, width)
					} else {
						m.logs = append(m.logs, line)
						line = state
					}
				}
				m.logs = append(m.logs, line)
			}
		}
		if index == m.styledIndex && m.styled != "" {
			m.logs = appendStyledRows(m.logs, m.styled, width)
		} else if text := strings.TrimRight(clean(step.Text), "\n"); text != "" {
			text = strings.ReplaceAll(text, "\t", "    ")
			m.logs = append(m.logs, strings.Split(ansi.Hardwrap(text, width, true), "\n")...)
		}
		if step.Problem != "" {
			m.logs = append(m.logs, warning.Render(singleLine(step.Problem)))
		}
	}
	if len(m.logs) == 0 && len(m.steps) != 0 {
		m.logs = []string{"No output yet."}
	}
	m.scroll = min(m.scroll, max(0, len(m.logs)-m.outputHeight()))
}

func (m *dashboard) outputHeight() int {
	return max(1, m.height-len(m.footer())-2)
}

func (m *dashboard) outputLines(height int) []string {
	row := m.rows[m.selected]
	mode := ""
	if m.paused {
		mode = warning.Render("Paused · G resume")
	} else if row.Live && m.connected {
		mode = good.Render("● LIVE")
	}
	name := middle(singleLine(row.ID), max(3, m.width-ansi.StringWidth(mode)-1))
	lines := []string{pair(accent.Render(name)+"  "+singleLine(row.Description), mode, m.width)}
	if !row.HasOutput() {
		switch {
		case row.Pending:
			return lines
		case row.Status == "Up to date":
			if row.Detail == "" {
				return lines
			}
			message := ansi.Hardwrap(singleLine(row.Detail), m.width, true)
			return append(lines, strings.Split(message, "\n")...)
		case row.Status == "Not started":
			return append(lines, "No execution yet. Press Esc to return to cards.")
		default:
			return append(lines, "No commands were executed.")
		}
	}
	if len(m.logs) == 0 {
		return append(lines, "Loading output…")
	}
	count := max(0, height-1)
	end := len(m.logs) - min(m.scroll, max(0, len(m.logs)-count))
	return append(lines, m.logs[max(0, end-count):end]...)
}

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
