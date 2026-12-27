package main

import (
	"fmt"
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type logMatch struct {
	row, start, length int
}

type logSearch struct {
	query   string
	pattern *regexp.Regexp
	matches []logMatch
	current int
}

func (m *dashboard) follow() tea.Cmd {
	m.search = logSearch{}
	m.scroll, m.paused = 0, false
	return m.readOutput()
}

func (m *dashboard) searchLogs(query string) tea.Cmd {
	if query == "" {
		return m.follow()
	}
	pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		m.notice = "Search too long"
		return nil
	}
	m.search = logSearch{query: query, pattern: pattern}
	m.formatOutput()
	return nil
}

func (s logSearch) header(width int) string {
	count := "No matches"
	if len(s.matches) > 0 {
		count = fmt.Sprintf("%d/%d", s.current+1, len(s.matches))
	}
	if width >= len(count)+28 {
		count += "  n/N next/prev"
	}
	if width < len(count)+5 {
		return accent.Render(count)
	}
	return pair(accent.Render("/"+s.query), muted.Render(count), width)
}

// Match before wrapping, then locate the first byte on the displayed rows.
func (m *dashboard) indexLogLine(text string, first int) {
	s := &m.search
	row, offset, end := first-1, 0, 0
	for _, indexes := range s.pattern.FindAllStringIndex(text, -1) {
		for indexes[0] >= end {
			row++
			offset = end
			end += len(ansi.Strip(m.logs[row]))
		}
		s.matches = append(s.matches, logMatch{row, indexes[0] - offset, indexes[1] - indexes[0]})
	}
}

func (m *dashboard) appendLogText(text string, width int, styled bool) {
	if m.search.query == "" {
		if styled {
			m.logs = appendStyledRows(m.logs, text, width)
		} else {
			m.logs = append(m.logs, strings.Split(ansi.Hardwrap(text, width, true), "\n")...)
		}
		return
	}
	for line := range strings.SplitSeq(text, "\n") {
		first := len(m.logs)
		if styled {
			m.logs = appendStyledRows(m.logs, line, width)
			line = ansi.Strip(line)
		} else {
			m.logs = append(m.logs, strings.Split(ansi.Hardwrap(line, width, true), "\n")...)
		}
		m.indexLogLine(line, first)
	}
}

func (m *dashboard) selectMatch(delta int) {
	s := &m.search
	n := len(s.matches)
	if n == 0 {
		return
	}
	s.current = (s.current + delta + n) % n
	height := m.outputHeight()
	start := max(0, s.matches[s.current].row-height/2)
	m.scroll = max(0, len(m.logs)-start-height)
}

func (m *dashboard) highlightMatch(lines []string, first int) {
	s := &m.search
	if len(s.matches) == 0 {
		return
	}
	match := s.matches[s.current]
	for i := match.row; i < first+len(lines) && match.length > 0; i++ {
		line := ansi.Strip(m.logs[i])
		end := min(len(line), match.start+match.length)
		if i >= first {
			lines[i-first] = line[:match.start] + accent.Reverse(true).Render(line[match.start:end]) + line[end:]
		}
		match.length -= end - match.start
		match.start = 0
	}
}
