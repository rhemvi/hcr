package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

func (m *dashboard) setMachines(machines []runner.MachineStatus) {
	m.allMachines = machines
	if m.filters.machine != "" {
		m.machines = nil
		for _, machine := range machines {
			if m.filters.matchesMachine(machine.Name) {
				m.machines = append(m.machines, machine)
			}
		}
	} else {
		m.machines = machines
	}
	m.connectedCount = 0
	m.remoteIssue = ""
	var problem runner.MachineStatus
	issues := 0
	for _, machine := range m.machines {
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
	if !m.connected || m.scope != remoteProjects || len(m.machines) == 0 {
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
