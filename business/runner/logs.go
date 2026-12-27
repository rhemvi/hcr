package runner

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

func (s *Service) logRows(ctx context.Context, remote bool) ([]Row, error) {
	if remote {
		return s.List(ctx)
	}
	records, err := s.records(ctx)
	if err != nil {
		return nil, err
	}
	return s.localRows(ctx, records)
}

func logTarget(rows []Row, root, id string) (Row, error) {
	var task, terminal *Row
	for i := range rows {
		r := &rows[i]
		if task == nil && r.Machine == "" && r.Root == root && r.ID == id {
			task = r
		}
		if r.ControlAddress() == id {
			terminal = r
		} else if terminal == nil && r.output != nil {
			for _, step := range r.output.steps {
				if step.Address == id {
					terminal = r
					break
				}
			}
		}
	}
	if task != nil {
		if terminal != nil && terminal.Machine != "" {
			return Row{}, fmt.Errorf("%q matches both a local task and a remote terminal", id)
		}
		return *task, nil
	}
	if terminal != nil {
		return *terminal, nil
	}
	return Row{}, fmt.Errorf("no HCR task %q in %s or task with that address", id, root)
}

// Logs tails the combined command history once, then follows only the selected run.
func (s *Service) Logs(ctx context.Context, id string, tail int, follow bool, out io.Writer) error {
	rows, err := s.logRows(ctx, strings.Contains(id, "/"))
	if err != nil {
		return err
	}
	row, err := logTarget(rows, s.Root(), id)
	if err != nil {
		return err
	}
	if !row.HasOutput() && (!follow || !row.Pending) {
		return fmt.Errorf("no output for %q (%s)", id, row.Status)
	}
	seen := make(map[string]bool)
	for {
		previous, err := s.logSnapshot(ctx, row, tail, follow, seen, out)
		if err != nil || !follow || !row.Live && !row.Pending {
			return err
		}
		if err := s.followCommand(ctx, row, previous, out); err != nil {
			return err
		}
		rows, err = s.logRows(ctx, row.Machine != "")
		if err != nil {
			return err
		}
		found := false
		for _, next := range rows {
			if next.Root == row.Root && next.ID == row.ID && next.SameRun(row) && next.Instance == row.Instance {
				row, found = next, true
				break
			}
		}
		if !found {
			return nil
		}
		tail = -1
	}
}

func (s *Service) logSnapshot(ctx context.Context, row Row, tail int, follow bool, seen map[string]bool, out io.Writer) (string, error) {
	if row.output == nil {
		return "", nil
	}
	steps := row.output.steps
	var previous string
	var lines []string
	if tail >= 0 {
		lines = make([]string, len(steps))
	}
	for index := range steps {
		i := index
		if tail >= 0 {
			i = len(steps) - 1 - index
		}
		step := steps[i]
		live := follow && row.Live && step.Address == row.Address
		if step.Problem != "" {
			if tail == 0 || follow && row.Pending {
				continue
			}
			return "", fmt.Errorf("%s: %s", row.ID, step.Problem)
		}
		address := row.route(step.Address)
		if seen[address] {
			continue
		}
		seen[address] = true
		if tail == 0 && !live {
			continue
		}
		text, err := s.client.ReadHistory(ctx, address)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", step.Address, err)
		}
		text = strings.TrimRight(text, "\n")
		if live {
			previous = text
		}
		if tail >= 0 {
			lines[i], tail = lastLines(text, tail)
		} else if err := writeLog(out, text); err != nil {
			return "", err
		}
	}
	for _, text := range lines {
		if err := writeLog(out, text); err != nil {
			return "", err
		}
	}
	return previous, nil
}

func lastLines(text string, n int) (string, int) {
	if n == 0 || text == "" {
		return "", n
	}
	end := len(text)
	for n > 0 {
		n--
		end = strings.LastIndexByte(text[:end], '\n')
		if end < 0 {
			return text, n
		}
	}
	return text[end+1:], 0
}

func writeLog(out io.Writer, text string) error {
	if text == "" {
		return nil
	}
	if _, err := io.WriteString(out, text); err != nil {
		return err
	}
	_, err := io.WriteString(out, "\n")
	return err
}

// Core drops old lines when its scrollback fills. Match only whole line boundaries.
func logDelta(previous, text string) string {
	if previous == "" {
		return text
	}
	if rest, ok := strings.CutPrefix(text, previous); ok {
		return strings.TrimPrefix(rest, "\n")
	}
	for suffix := previous; suffix != ""; {
		_, suffix, _ = strings.Cut(suffix, "\n")
		if rest, ok := strings.CutPrefix(text, suffix); suffix != "" && ok && (rest == "" || rest[0] == '\n') {
			return strings.TrimPrefix(rest, "\n")
		}
	}
	for {
		old, before, more := strings.Cut(previous, "\n")
		line, after, _ := strings.Cut(text, "\n")
		if !more || old != line {
			return text
		}
		previous, text = before, after
	}
}

// Read after checking state so that a fast exit still gets one final snapshot.
func (s *Service) followCommand(ctx context.Context, row Row, previous string, out io.Writer) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		if row.Pending {
			return nil
		}
		address := row.route(row.Address)
		term, err := s.client.Get(ctx, address)
		if err != nil {
			return err
		}
		if !row.matchesControl(term) {
			return fmt.Errorf("terminal %s changed while following logs", row.Address)
		}
		text, err := s.client.ReadHistory(ctx, address)
		if err != nil {
			return err
		}
		text = strings.TrimRight(text, "\n")
		if err := writeLog(out, logDelta(previous, text)); err != nil {
			return err
		}
		if term.State != "live" {
			return nil
		}
		previous = text
	}
}
