package core

import (
	"bytes"
	"io"

	"github.com/charmbracelet/x/ansi"
)

type transcript struct {
	out    io.Writer
	parser *ansi.Parser
	text   bytes.Buffer
}

// Transcript removes terminal modes and translates replayed screen rows for non-interactive viewers.
func Transcript(out io.Writer) io.Writer {
	s := &transcript{out: out, parser: ansi.NewParser()}
	line := false
	s.parser.SetHandler(ansi.Handler{
		Print: func(r rune) { s.text.WriteRune(r); line = true },
		Execute: func(b byte) {
			if b == '\n' || b == '\t' {
				s.text.WriteByte(b)
				line = b != '\n'
			}
		},
		HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
			if line && cmd == 'H' {
				s.text.WriteByte('\n')
				line = false
			}
		},
	})
	return s
}

func (s *transcript) Write(p []byte) (int, error) {
	s.parser.Parse(p)
	if _, err := s.text.WriteTo(s.out); err != nil {
		return 0, err
	}
	return len(p), nil
}
