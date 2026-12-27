package main

import (
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

func outputSummary(row runner.Row) string {
	if row.Status == runner.StatusUpToDate {
		return ""
	}
	detail := singleLine(row.Detail)
	var result string
	style := failed
	switch row.Status {
	case runner.StatusCompleted:
		result, style = "✓ Task completed successfully", good
	case runner.StatusReady:
		result, style = "✓ Readiness check passed", good
	case runner.StatusFailed:
		result = "✗ Task failed"
		if detail == "Task failed" {
			detail = ""
		}
	case runner.StatusTimedOut:
		result = "✗ Timed out"
	case runner.StatusBlocked:
		result = "Task could not start"
	case runner.StatusStopped:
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
	m.search.matches = m.search.matches[:0]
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
			if title != "" && state != "" && !strings.Contains(title, "\n") && ansi.StringWidth(title)+ansi.StringWidth(state)+2 <= width {
				m.appendLogText(pair(good.Render(title), state, width), width, true)
			} else {
				if title != "" {
					m.appendLogText(good.Render(title), width, true)
				}
				if state != "" {
					m.appendLogText(state, width, true)
				}
			}
		}
		if index == m.styledIndex && m.styled != "" {
			m.appendLogText(m.styled, width, true)
		} else if text := strings.TrimRight(clean(step.Text), "\n"); text != "" {
			text = strings.ReplaceAll(text, "\t", "    ")
			m.appendLogText(text, width, false)
		}
		if step.Problem != "" {
			m.appendLogText(warning.Render(singleLine(step.Problem)), width, true)
		}
	}
	if len(m.logs) == 0 && len(m.steps) != 0 {
		m.logs = []string{"No output yet."}
	}
	m.scroll = min(m.scroll, max(0, len(m.logs)-m.outputHeight()))
	if m.search.query != "" && len(m.logs) != 0 {
		if !m.paused {
			m.paused = true
			m.stopRead()
		}
		m.selectMatch(0)
	}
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
		case row.Status == runner.StatusUpToDate:
			if row.Detail == "" {
				return lines
			}
			message := ansi.Hardwrap(singleLine(row.Detail), m.width, true)
			return append(lines, strings.Split(message, "\n")...)
		case row.Status == runner.StatusNotStarted:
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
	first := max(0, end-count)
	lines = append(lines, m.logs[first:end]...)
	m.highlightMatch(lines[1:], first)
	return lines
}
