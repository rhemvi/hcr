package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rhemvi/hcr/business/runner"
)

func writeScreen(t testing.TB, s *liveScreen, text string) {
	t.Helper()
	n, err := s.Write([]byte(text))
	if n != len(text) || err != nil {
		t.Fatalf("write %d: %v", n, err)
	}
}

func TestStreamScreen(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"progress", "0%\r50%\r100%", "100%"},
		{"clear screen", "obsolete\r\nnext\x1b[2J\x1b[Hnew", "obsolete\nnext\nnew"},
		{"clear history", "obsolete\r\nnext\x1b[2J\x1b[3J\x1b[Hnew", "new"},
		{"unicode", "猫 🐾 café", "猫 🐾 café"},
		{"queries", "a\x1b[6n\x1b[c\x1b]10;?\x07b", "ab"},
		{"links", "\x1b]8;;https://invalid\x07click\x1b]8;;\x07", "click"},
		{"controls", "\x1b]0;title\x07\x1b]52;c;Zm9v\x07text\x07", "text"},
		{"alternate", "base\x1b[?1049hother\x1b[?1049l", "base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newLiveScreen()
			defer s.close()
			for i := 0; i < len(tc.input); i++ {
				writeScreen(t, s, tc.input[i:i+1])
			}
			if got := s.snapshot(); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
			if len(s.dirty) != 1 {
				t.Fatal("updates should coalesce")
			}
		})
	}
}

func TestStreamColorAndScrollback(t *testing.T) {
	s := newLiveScreen()
	defer s.close()
	if err := s.Resize(40, 3); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 130; i++ {
		writeScreen(t, s, fmt.Sprintf("line%03d\r\n", i))
	}
	writeScreen(t, s, "\x1b[1;38;2;12;34;56mcolor\x1b[0m")
	got := s.snapshot()
	if !strings.Contains(got, "12;34;56") || !strings.HasSuffix(ansi.Strip(got), "color") || !strings.HasPrefix(got, "line028") || strings.Count(got, "\n") != 102 {
		t.Fatalf("scrollback %q", got)
	}
	for _, size := range [][2]int{{0, 1}, {1, 0}, {65535, 65535}} {
		if s.Resize(size[0], size[1]) == nil {
			t.Fatalf("invalid size %v", size)
		}
	}
}

func nextDashboardMessage(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("missing dashboard command")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	select {
	case msg := <-result:
		return msg
	case <-time.After(4 * time.Second):
		t.Fatal("dashboard command stalled")
		return nil
	}
}

func (q qaCore) dashboardStream(t *testing.T) {
	measured, meter := q.metered(t)
	first, started, advance := qaGate(t)
	defer advance()
	last, updated, finish := qaGate(t)
	defer finish()
	final, entered, release := qaGate(t)
	defer release()
	s := measured.project(t, `  demo:
    silent: true
    cmds:
      - echo prepare
      - |
        seq 25
        printf '\033[31mred\033[0m\r\n'
        curl --noproxy "*" -fsS `+first+`
        printf 'old\r\033[2K\033[32mgreen\033[0m\r\n'
        curl --noproxy "*" -fsS `+last+`
      - |
        printf '\033[34mfinal step\033[0m\r\n'
        curl --noproxy "*" -fsS `+final+`
        echo finished
`)
	run := qaLaunch(t, s, "demo")
	started()
	m := newDashboard(s, "")
	defer m.cancel()
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 20})
	loadRows(m)
	defer m.cancelWatch()
	meter.counts()
	next := m.key("enter")
	frame := func(want string) {
		t.Helper()
		for range 8 {
			msg := nextDashboardMessage(t, next)
			f, ok := msg.(output)
			if !ok || f.stream == nil {
				t.Fatalf("expected live output, got %+v", msg)
			}
			_, next = m.Update(msg)
			if strings.Contains(ansi.Strip(m.styled), want) {
				if !strings.Contains(m.styled, "\x1b[") || len(m.logs) == 0 || m.logs[0] != "prepare" {
					t.Fatalf("missing style or earlier step: %q", m.logs)
				}
				return
			}
		}
		t.Fatalf("missing %s: %q", want, m.styled)
	}
	frame("red")
	if got := meter.counts(); got["hello"] != 1 || got["terminal.read"] != 1 {
		t.Fatalf("expected one observer and one historical read: %v", got)
	}
	idle := make(chan tea.Msg, 1)
	wait := next
	go func() { idle <- wait() }()
	select {
	case msg := <-idle:
		t.Fatalf("idle observer polled or ended: %T", msg)
	case <-time.After(1100 * time.Millisecond):
	}
	next = func() tea.Msg { return <-idle }
	advance()
	updated()
	frame("green")
	if strings.Contains(m.styled, "old") {
		t.Fatal(m.styled)
	}
	if got := meter.counts(); got["terminal.read"] != 0 || got["hello"] != 0 {
		t.Fatalf("unexpected polling or reattachment: %v", got)
	}
	m.key("g")
	if !m.paused || !strings.Contains(m.View().Content, "Paused") || !strings.Contains(m.View().Content, "prepare") {
		t.Fatal("did not pause live output")
	}
	next = m.key("G")
	frame("green")
	m.key("esc")
	if msg := nextDashboardMessage(t, next); msg != nil {
		m.Update(msg)
	}
	if m.styled != "" || m.showOutput {
		t.Fatal("escaped stream still visible")
	}
	next = m.key("enter")
	frame("green")
	finish()
	entered()
	_, next = m.Update(m.key("r")())
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "green") {
		t.Fatalf("previous output disappeared between commands: %q", view)
	}
	frame("final step")
	release()
	q.wait(t, run, true)
	_, read := m.Update(m.key("r")())
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "final step") {
		t.Fatalf("live output disappeared before history arrived: %q", view)
	}
	m.Update(nextDashboardMessage(t, read))
	if m.styled != "" || !m.complete || !strings.Contains(ansi.Strip(m.View().Content), "finished") {
		t.Fatalf("finished output: %q", m.logs)
	}
	m.key("esc")
	meter.counts()
	m.Update(nextDashboardMessage(t, m.key("enter")))
	if got := meter.counts(); got["hello"] != 0 || got["terminal.read"] != 3 || m.styled != "" {
		t.Fatalf("expected plain history on reopen: %v", got)
	}
}

func BenchmarkStream(b *testing.B) {
	for _, tc := range []struct{ name, input string }{
		{"color", strings.Repeat("\x1b[32mPASS\x1b[0m build step\r\n", 128)},
		{"progress", strings.Repeat("\r\x1b[2Kbuilding 80%", 128)},
		{"unicode", strings.Repeat("测试 café 🐾\r\n", 128)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s := newLiveScreen()
			defer s.close()
			data := []byte(tc.input)
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := s.Write(data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("frame120x40", func(b *testing.B) {
		s := newLiveScreen()
		defer s.close()
		if err := s.Resize(120, 40); err != nil {
			b.Fatal(err)
		}
		writeScreen(b, s, strings.Repeat("\x1b[32mPASS\x1b[0m "+strings.Repeat("x", 100)+"\r\n", 150))
		b.ReportAllocs()
		for b.Loop() {
			_ = s.snapshot()
		}
	})
}

func TestStreamCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := newLiveScreen()
	defer s.close()
	o := observation{ctx: ctx, screen: s}
	cancel()
	if msg := nextDashboardMessage(t, o.next); msg != nil {
		t.Fatal("idle observer did not stop")
	}
}

func TestStyledWrapping(t *testing.T) {
	lines := appendStyledRows(nil, "\x1b[31mred猫xyz\x1b[m\nend", 3)
	if got := ansi.Strip(strings.Join(lines, "|")); got != "red|猫x|yz|end" {
		t.Fatalf("wrap: %q", lines)
	}
	for _, line := range lines[:3] {
		if !strings.HasPrefix(line, "\x1b[31m") || !strings.HasSuffix(line, ansi.ResetStyle) {
			t.Fatalf("incomplete style: %q", line)
		}
	}
	if lines[3] != "end" {
		t.Fatal("style escaped live output")
	}
}

func BenchmarkDashboardStream(b *testing.B) {
	for _, width := range []int{120, 64} {
		b.Run(fmt.Sprintf("width%d", width), func(b *testing.B) {
			s := newLiveScreen()
			defer s.close()
			if err := s.Resize(120, 40); err != nil {
				b.Fatal(err)
			}
			writeScreen(b, s, strings.Repeat("\x1b[32mPASS\x1b[0m "+strings.Repeat("x", 100)+"\r\n", 150))
			m := setup(&tasks{rows: []runner.Row{api}})
			defer m.cancel()
			m.showOutput = true
			m.width, m.height = width, 40
			m.steps = []runner.Step{{Status: "Running", Address: api.Address}}
			b.ReportAllocs()
			for b.Loop() {
				m.styled = s.snapshot()
				m.formatOutput()
				_ = m.View()
			}
		})
	}
}

type brokenObserver struct{ *tasks }

func (s brokenObserver) ReadHistory(context.Context, runner.Row, []runner.Step) ([]runner.Step, int) {
	return []runner.Step{{Status: "Running", Address: api.Address}}, 0
}

func (s brokenObserver) Attach(_ context.Context, _ runner.Row, in *os.File, _ io.Writer) error {
	if in != nil {
		panic("observer should never accept input")
	}
	return io.ErrUnexpectedEOF
}

func TestStreamFailureFallback(t *testing.T) {
	s := brokenObserver{&tasks{rows: []runner.Row{api}, logs: "safe text"}}
	m := newDashboard(s, "")
	defer m.cancel()
	loadRows(m)
	defer m.cancelWatch()
	ended := nextDashboardMessage(t, m.key("enter"))
	if msg, ok := ended.(streamEnded); !ok || msg.err != io.ErrUnexpectedEOF {
		t.Fatalf("expected stream failure: %+v", ended)
	}
	_, read := m.Update(ended)
	_, retry := m.Update(nextDashboardMessage(t, read))
	if retry == nil || m.styled != "" || strings.Join(m.logs, "") != "safe text" {
		t.Fatalf("missing fallback or retry: %q", m.logs)
	}
	m.key("esc")
	if _, cmd := m.Update(ended); cmd != nil {
		t.Fatal("stale failure restarted observation")
	}
}

func TestStreamRedrawLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newLiveScreen()
		defer s.close()
		o := observation{ctx: t.Context(), screen: s}
		writeScreen(t, s, "begin")
		start := time.Now()
		if f := o.next().(output); f.styled != "begin" || time.Since(start) != 0 {
			t.Fatal("first frame was delayed")
		}
		for i := range 1000 {
			writeScreen(t, s, fmt.Sprintf("\r%04d", i))
		}
		f := o.next().(output)
		if f.styled != "0999n" || time.Since(start) != time.Second/30 {
			t.Fatalf("last frame %q at %v", f.styled, time.Since(start))
		}
	})
}
