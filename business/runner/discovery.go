package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rhemvi/hcr/business/project"
	"github.com/rhemvi/hcr/foundation/core"
)

const (
	DiscoverProtocol = "--hcr-discover-v1"
	discoveryTTL     = 15 * time.Second
)

type Discovery struct {
	Root  string               `json:"root"`
	Tasks []project.Definition `json:"tasks"`
}

type discoveryEntry struct {
	tasks   []project.Definition
	expires time.Time
}

type discoveryCache struct {
	mu      sync.Mutex
	entries map[RegisteredProject]discoveryEntry
}

func discoverRemote(ctx context.Context, client core.Client, id, dir string) (Discovery, error) {
	result, err := client.Exec(ctx, id, dir, []string{"hcr", DiscoverProtocol})
	if err != nil {
		return Discovery{}, fmt.Errorf("check the remote directory and hcr on Core's PATH: %w", err)
	}
	if *result.Code != 0 {
		detail := strings.TrimSpace(strings.Map(func(r rune) rune {
			if unsafeText(r) {
				return ' '
			}
			return r
		}, string(result.Stderr)))
		if strings.Contains(detail, DiscoverProtocol) || detail == "" {
			return Discovery{}, fmt.Errorf("remote discovery failed; check that remote hcr supports %s", DiscoverProtocol)
		}
		return Discovery{}, errors.New(detail)
	}
	var data Discovery
	if err := json.Unmarshal(result.Stdout, &data); err != nil || !validRoot(data.Root) {
		return Discovery{}, errors.New("invalid remote project discovery response")
	}
	if len(data.Tasks) == 0 {
		return Discovery{}, fmt.Errorf("no public Taskfile tasks in %s", data.Root)
	}
	for _, task := range data.Tasks {
		if task.Name == "" || strings.IndexFunc(task.Name, unsafeText) >= 0 {
			return Discovery{}, errors.New("invalid remote task name")
		}
	}
	return data, nil
}

func (s *Service) fetchRegistered(ctx context.Context, p RegisteredProject) ([]project.Definition, error) {
	data, err := discoverRemote(ctx, s.client, p.MachineID, p.Root)
	if err != nil {
		return nil, err
	}
	if data.Root != p.Root {
		return nil, fmt.Errorf("registered project %q now resolves to %q; register it again", p.Root, data.Root)
	}
	return data.Tasks, nil
}

// Cache definitions, not mutable rows carrying run state or qualified addresses.
func (s *Service) discoverRegistered(ctx context.Context, p RegisteredProject) ([]Row, error) {
	cache := &s.discovery
	cache.mu.Lock()
	entry := cache.entries[p]
	cache.mu.Unlock()
	if !time.Now().Before(entry.expires) {
		tasks, err := s.fetchRegistered(ctx, p)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		entry = discoveryEntry{tasks: tasks, expires: now.Add(discoveryTTL)}
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = make(map[RegisteredProject]discoveryEntry)
		}
		for key, old := range cache.entries {
			if !now.Before(old.expires) {
				delete(cache.entries, key)
			}
		}
		cache.entries[p] = entry
		cache.mu.Unlock()
	}
	rows := make([]Row, len(entry.tasks))
	for i, t := range entry.tasks {
		rows[i] = Row{Root: p.Root, ID: t.Name, Description: t.Description, Status: StatusNotStarted, Registered: true}
	}
	return rows, nil
}

func (s *Service) startRegistered(ctx context.Context, row Row) (Submission, error) {
	if row.Machine == "" || !row.Registered || row.Local || !row.CanStart() || strings.HasPrefix(row.ID, "-") || strings.Contains(row.ID, "=") {
		return Submission{}, fmt.Errorf("cannot start remote task %q", row.ID)
	}
	projects, err := s.registered(ctx)
	if err != nil {
		return Submission{}, err
	}
	for _, p := range projects {
		if p.MachineID != row.MachineID || p.Root != row.Root {
			continue
		}
		tasks, err := s.fetchRegistered(ctx, p)
		if err != nil {
			return Submission{}, err
		}
		if !slices.ContainsFunc(tasks, func(t project.Definition) bool { return t.Name == row.ID }) {
			return Submission{}, fmt.Errorf("task %q no longer exists in %s", row.ID, p.Root)
		}
		return submitRemote(ctx, s.client, row.Machine, p.Root, []string{"run", "--detach", row.ID}, row)
	}
	return Submission{}, fmt.Errorf("project %q is no longer registered on %s", row.Root, row.Machine)
}
