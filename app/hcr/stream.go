package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/rhemvi/hcr/business/runner"
)

type liveScreen struct {
	mu    sync.Mutex
	term  *cvt.Emulator
	dirty chan struct{}
}

// Drain VT replies locally. A read-only observer must never answer terminal queries.
func newLiveScreen() *liveScreen {
	term := cvt.NewEmulator(80, 24)
	term.SetScrollbackSize(100)
	go func() { _, _ = io.Copy(io.Discard, term) }()
	return &liveScreen{term: term, dirty: make(chan struct{}, 1)}
}

func (s *liveScreen) close() {
	_ = s.term.Close()
}

func (s *liveScreen) Resize(cols, rows int) error {
	if cols < 1 || rows < 1 || cols > 2048 || rows > 1024 || cols*rows > 262144 {
		return fmt.Errorf("unsupported terminal grid %dx%d", cols, rows)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.term.Resize(cols, rows)
	return nil
}

func (s *liveScreen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.term.Write(p)
	select {
	case s.dirty <- struct{}{}:
	default:
	}
	return n, err
}

// Only render cell text and styles. Never replay links or command control sequences.
func (s *liveScreen) snapshot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.term
	history := t.ScrollbackLen()
	if t.IsAltScreen() {
		history = 0
	}
	var out strings.Builder
	line := make(uv.Line, t.Width())
	for y := -history; y < t.Height(); y++ {
		if y > -history {
			out.WriteByte('\n')
		}
		n := 0
		for x := range line {
			var c *uv.Cell
			if y < 0 {
				c = t.ScrollbackCellAt(x, history+y)
			} else {
				c = t.CellAt(x, y)
			}
			if c == nil {
				break
			}
			line[x] = *c
			line[x].Link = uv.Link{}
			if strings.IndexFunc(c.Content, unicode.IsControl) >= 0 {
				line[x] = uv.EmptyCell
			}
			if !line[x].Equal(&uv.EmptyCell) {
				n = x + 1
			}
		}
		out.WriteString(line[:n].Render())
	}
	return strings.TrimRight(out.String(), "\n")
}

type observation struct {
	ctx       context.Context
	screen    *liveScreen
	steps     []runner.Step
	index     int
	done      chan error
	nextFrame time.Time
}

func observe(ctx context.Context, service dashboardService, row runner.Row, steps []runner.Step, index int) tea.Msg {
	o := &observation{
		ctx: ctx, screen: newLiveScreen(), steps: steps, index: index,
		done: make(chan error, 1),
	}
	go func() {
		err := service.Attach(ctx, row, nil, o.screen)
		o.screen.close()
		o.done <- err
	}()
	return o.next()
}

func (o *observation) next() tea.Msg {
	select {
	case <-o.ctx.Done():
		return nil
	case err := <-o.done:
		return streamEnded{o.ctx, err}
	case <-o.screen.dirty:
	}
	if delay := time.Until(o.nextFrame); delay > 0 {
		select {
		case <-o.ctx.Done():
			return nil
		case err := <-o.done:
			return streamEnded{o.ctx, err}
		case <-time.After(delay):
		}
	}
	text := o.screen.snapshot()
	o.nextFrame = time.Now().Add(time.Second / 30)
	return output{ctx: o.ctx, steps: o.steps, stream: o, styled: text}
}

type streamEnded struct {
	ctx context.Context
	err error
}

// A terminal may finish between listing and attaching. Refresh its plain snapshot before retrying.
func (msg streamEnded) fallback(service dashboardService, row runner.Row, previous []runner.Step) tea.Cmd {
	return func() tea.Msg {
		steps := service.Read(msg.ctx, row, previous)
		if msg.err != nil {
			for i, step := range steps {
				if step.Address == row.Address && step.Problem != "" {
					steps[i].Problem += " (live stream: " + msg.err.Error() + ")"
				}
			}
		}
		return output{ctx: msg.ctx, steps: steps}
	}
}
