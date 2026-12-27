package main

import (
	"cmp"
	"slices"
	"sort"

	"github.com/rhemvi/hcr/business/runner"
)

type scope int

const (
	allProjects scope = iota
	localProject
	localActive
	remoteProjects
)

var scopeNames = [...]string{"All", "Project", "This PC", "Remote"}

type projectGroup struct {
	machine       string
	root          string
	first, end    int
	live, pending int
}

type cardBand struct {
	first, end, group int
}

// Keep Taskfile order within a project, including local tasks discovered through Core.
func (m *dashboard) setRows(rows []runner.Row) {
	root := m.service.Root()
	compare := func(a, b runner.Row) int {
		if a.Machine != b.Machine {
			return cmp.Compare(a.Machine, b.Machine)
		}
		if a.Root == b.Root {
			return 0
		}
		if a.Root == root {
			return -1
		}
		if b.Root == root {
			return 1
		}
		return cmp.Compare(a.Root, b.Root)
	}
	if !slices.IsSortedFunc(rows, compare) {
		slices.SortStableFunc(rows, compare)
	}
	m.all = rows
	m.filter(false)
}

func (m *dashboard) filter(switched bool) {
	var previous runner.Row
	if len(m.rows) != 0 {
		previous = m.rows[m.selected]
	}
	m.rows = m.all
	switch {
	case m.scope == localProject && m.filters == (cardFilters{}):
		root := m.service.Root()
		for i, row := range m.all {
			if row.Machine != "" || row.Root != root {
				m.rows = m.all[:i]
				break
			}
		}
	case m.scope != allProjects || m.filters != (cardFilters{}):
		root := m.service.Root()
		m.active = m.active[:0]
		for _, row := range m.all {
			switch m.scope {
			case localProject:
				if row.Machine != "" || row.Root != root {
					continue
				}
			case localActive:
				if row.Machine != "" || !row.Live && !row.Pending {
					continue
				}
			case remoteProjects:
				if row.Machine == "" || !row.Live && !row.Pending && !row.Registered {
					continue
				}
			}
			if m.filters.matches(row) {
				m.active = append(m.active, row)
			}
		}
		m.rows = m.active
	}
	m.groups = m.groups[:0]
	match := -1
	for i, row := range m.rows {
		if i == 0 || m.rows[i-1].MachineID != row.MachineID || m.rows[i-1].Root != row.Root {
			m.groups = append(m.groups, projectGroup{machine: row.Machine, root: row.Root, first: i})
		}
		group := &m.groups[len(m.groups)-1]
		group.end = i + 1
		if row.Live {
			group.live++
		} else if row.Pending {
			group.pending++
		}
		if row.MachineID != previous.MachineID || row.Root != previous.Root || row.ID != previous.ID {
			continue
		}
		if match < 0 && row.Instance == previous.Instance {
			match = i
		}
		if row.SameRun(previous) && (match < 0 || !m.rows[match].SameRun(previous) || row.Address == previous.Address) {
			match = i
		}
	}
	if match >= 0 {
		m.selected = match
		row := m.rows[match]
		if !row.SameRun(previous) {
			m.resetLogs()
		} else if !row.SameOutput(previous) || row.Live != previous.Live {
			m.stopRead()
			m.complete = false
		}
	} else {
		m.selected = max(0, min(m.selected, len(m.rows)-1))
		if switched {
			m.selected = 0
		}
		m.showOutput = false
		m.resetLogs()
	}
	m.layout()
}

func (m *dashboard) layout() {
	m.bands = m.bands[:0]
	cols := m.columns()
	for i, group := range m.groups {
		for first := group.first; first < group.end; first += cols {
			m.bands = append(m.bands, cardBand{first, min(group.end, first+cols), i})
		}
	}
}

func (m *dashboard) selectedBand() int {
	return sort.Search(len(m.bands), func(i int) bool { return m.bands[i].end > m.selected })
}

func (m *dashboard) move(dx, dy int) {
	i := m.selectedBand()
	if i+dy < 0 || i+dy >= len(m.bands) {
		return
	}
	col := m.selected - m.bands[i].first
	target := m.bands[i+dy]
	m.selected = max(target.first, min(target.first+col+dx, target.end-1))
}
