package runner

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/rhemvi/hcr/foundation/core"
)

const (
	managedLabel  = "hcr.managed"
	rootLabel     = "hcr.root"
	projectLabel  = "hcr.project"
	commandLabel  = "hcr.command"
	targetLabel   = "hcr.target"
	historyLabel  = "hcr.history"
	roleLabel     = "hcr.role"
	runLabel      = "hcr.run"
	instanceLabel = "hcr.instance"
	readyLabel    = "hcr.ready"
	coordinator   = "coordinator"
	application   = "task"
	probe         = "probe"
	deferred      = "deferred"
)

func projectID(root string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(root))) }

func terminalName(root, id string) string {
	hash := sha256.Sum256([]byte(root + "\x00" + id))
	return fmt.Sprintf("hcr-%x", hash[:12])
}

func labels(root, id, role, run string) map[string]string {
	return map[string]string{managedLabel: "1", rootLabel: root, projectLabel: projectID(root), commandLabel: id, roleLabel: role, runLabel: run}
}

func auxiliaryName(root, run, role, id string) string {
	return terminalName(root, run+"\x00"+role+"\x00"+id)
}

func owned(t core.Terminal) bool {
	l := t.Labels
	root, id, run := l[rootLabel], l[commandLabel], l[runLabel]
	if t.Address == "" || strings.Contains(t.Address, "/") || l[managedLabel] != "1" || !filepath.IsAbs(root) || filepath.Clean(root) != root || l[projectLabel] != projectID(root) || id == "" {
		return false
	}
	if instance := l[instanceLabel]; instance != "" {
		role := l[roleLabel]
		return (role == application || role == deferred) && strings.HasPrefix(run, "hcr-run-") &&
			t.Name == auxiliaryName(root, run, role, id+"\x00"+instance)
	}
	switch l[roleLabel] {
	case coordinator:
		return strings.HasPrefix(run, "hcr-run-") && t.Name == run && id == run
	case probe, deferred:
		return run != "" && t.Name == auxiliaryName(root, run, l[roleLabel], id)
	case application, "":
		return t.Name == terminalName(root, id)
	}
	return false
}
