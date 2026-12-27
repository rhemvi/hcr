package main

import (
	tea "charm.land/bubbletea/v2"
)

func (m *dashboard) key(key string) tea.Cmd {
	if key != "ctrl+c" {
		if m.prompt.field != "" {
			return m.editQuery(key)
		}
		if m.confirm != "" {
			action := m.confirm
			switch key {
			case "esc", "n", "q":
				m.confirm = ""
			case "enter":
				m.confirm = ""
				if m.localActions() && m.canConfirm() {
					return m.action(action)
				}
			}
			return nil
		}
		if m.help {
			switch key {
			case "esc", "?", "q":
				m.help, m.helpOffset = false, 0
			case "up", "k":
				m.helpOffset = max(0, m.helpOffset-1)
			case "down", "j":
				m.helpOffset = min(m.helpLimit(), m.helpOffset+1)
			}
			return nil
		}
	}
	switch key {
	case "?":
		m.help, m.helpOffset = true, 0
		return nil
	case "q", "ctrl+c":
		m.cancel()
		if m.pending {
			return nil
		}
		return tea.Quit
	case "r":
		m.notice = ""
		if m.cancelWatch == nil {
			return m.subscribe()
		}
		return m.refresh()
	}
	if key == "/" || !m.showOutput && (key == "m" || key == "p") {
		m.beginQuery(key)
		return nil
	}
	if !m.showOutput && key == "esc" && m.filters != (cardFilters{}) {
		m.setFilters(cardFilters{})
		return nil
	}
	if !m.showOutput && (key == "tab" || key == "shift+tab") {
		delta := scope(1)
		if key == "shift+tab" {
			delta = -1
		}
		m.scope = (m.scope + delta + scope(len(scopeNames))) % scope(len(scopeNames))
		m.filter(true)
		return nil
	}
	if !m.showOutput && m.scope == remoteProjects && (key == "pgup" || key == "pgdown") {
		size := m.machinePageSize(m.height - len(m.footer()) - 2)
		if size > 0 {
			last := (len(m.machines) - 1) / size
			m.machinePage = min(m.machinePage, last)
			if key == "pgup" {
				m.machinePage = max(0, m.machinePage-1)
			} else {
				m.machinePage = min(last, m.machinePage+1)
			}
		}
		return nil
	}
	if len(m.rows) == 0 || m.ctx.Err() != nil {
		return nil
	}
	if key == "a" || key == "c" {
		return m.action(key)
	}
	if m.showOutput {
		switch key {
		case "esc", "enter":
			m.showOutput = false
			m.resetLogs()
		case "n":
			m.selectMatch(1)
		case "N":
			m.selectMatch(-1)
		case "g", "home", "k", "up":
			if len(m.logs) <= m.outputHeight() {
				return nil
			}
			m.paused = true
			m.stopRead()
			top := max(0, len(m.logs)-m.outputHeight())
			m.scroll = min(m.scroll+1, top)
			if key == "g" || key == "home" {
				m.scroll = top
			}
		case "j", "down":
			m.scroll = max(0, m.scroll-1)
			if m.scroll > 0 {
				return nil
			}
			fallthrough
		case "G", "end":
			return m.follow()
		}
		return nil
	}
	switch key {
	case "left", "h":
		m.move(-1, 0)
	case "right", "l":
		m.move(1, 0)
	case "up", "k":
		m.move(0, -1)
	case "down", "j":
		m.move(0, 1)
	case "enter":
		m.showOutput = true
		return m.readOutput()
	case "d", "C":
		if m.connected && !m.syncing && m.localActions() {
			m.confirm = key
		}
	case "s", "R":
		return m.action(key)
	}
	return nil
}
