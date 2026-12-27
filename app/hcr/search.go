package main

import (
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

type cardFilters struct {
	task, machine, project string
}

func (f cardFilters) matchesMachine(name string) bool {
	if f.machine == "" {
		return true
	}
	if name == "" {
		name = "local this pc"
	}
	return strings.Contains(strings.ToLower(name), f.machine)
}

func (f cardFilters) matches(row runner.Row) bool {
	return f.matchesMachine(row.Machine) &&
		(f.project == "" || strings.Contains(strings.ToLower(row.Root), f.project)) &&
		(f.task == "" || strings.Contains(strings.ToLower(row.ID), f.task) || strings.Contains(strings.ToLower(singleLine(row.Description)), f.task))
}

func (f cardFilters) label() string {
	var parts []string
	if f.task != "" {
		parts = append(parts, "/"+f.task)
	}
	if f.machine != "" {
		parts = append(parts, "machine: "+f.machine)
	}
	if f.project != "" {
		parts = append(parts, "project: "+f.project)
	}
	return strings.Join(parts, "  ")
}

func (m *dashboard) setFilters(filters cardFilters) {
	if filters == m.filters {
		return
	}
	changedMachine := filters.machine != m.filters.machine
	m.filters = filters
	if changedMachine {
		m.machinePage = 0
		m.setMachines(m.allMachines)
	}
	m.filter(true)
}

const (
	taskField    = "Task"
	machineField = "Machine"
	projectField = "Project"
	logField     = "Logs"
)

type searchPrompt struct {
	field, text string
	original    cardFilters
	selection   taskKey
}

func (m *dashboard) beginQuery(key string) {
	p := searchPrompt{original: m.filters}
	if len(m.rows) > 0 {
		p.selection = keyOf(m.rows[m.selected])
	}
	switch {
	case m.showOutput:
		p.field, p.text = logField, m.search.query
	case key == "m":
		p.field, p.text = machineField, m.filters.machine
	case key == "p":
		p.field, p.text = projectField, m.filters.project
	default:
		p.field, p.text = taskField, m.filters.task
	}
	m.prompt = p
}

func (m *dashboard) promptLine() string {
	label := m.prompt.field + ": "
	hint := "Enter apply  Esc cancel  Ctrl+U clear"
	text := m.prompt.text + "▏"
	if m.width < len(label)+8 {
		label = "/"
	}
	if m.width < len(label)+len(hint)+12 {
		hint = ""
	}
	available := max(1, m.width-len(label)-len(hint)-1)
	if size := ansi.StringWidth(text); size > available {
		text = ansi.Cut(text, size-available, size)
	}
	return accent.Render(label) + text + strings.Repeat(" ", max(0, available-ansi.StringWidth(text)+1)) + muted.Render(hint)
}

func (m *dashboard) appendQuery(text string) {
	m.prompt.text += text
	m.previewQuery()
}

func (m *dashboard) previewQuery() {
	if m.prompt.field == logField {
		return
	}
	filters := m.filters
	text := strings.ToLower(m.prompt.text)
	switch m.prompt.field {
	case machineField:
		filters.machine = text
	case projectField:
		filters.project = text
	case taskField:
		filters.task = text
	}
	m.setFilters(filters)
}

func (m *dashboard) editQuery(key string) tea.Cmd {
	switch key {
	case "esc", "enter":
		p := m.prompt
		m.prompt = searchPrompt{}
		if key == "esc" {
			if p.field != logField {
				m.setFilters(p.original)
				for i, row := range m.rows {
					if keyOf(row) == p.selection {
						m.selected = i
						break
					}
				}
			}
		} else if p.field == logField {
			return m.searchLogs(p.text)
		}
	case "backspace", "ctrl+h":
		_, size := utf8.DecodeLastRuneInString(m.prompt.text)
		m.prompt.text = m.prompt.text[:len(m.prompt.text)-size]
		m.previewQuery()
	case "ctrl+u":
		m.prompt.text = ""
		m.previewQuery()
	case "space":
		m.appendQuery(" ")
	default:
		if r, size := utf8.DecodeRuneInString(key); size == len(key) && unicode.IsPrint(r) {
			m.appendQuery(key)
		}
	}
	return nil
}
