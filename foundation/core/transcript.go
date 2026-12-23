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

// Transcript translates observed terminal output into text without applying terminal modes.
func Transcript(out io.Writer) io.Writer {
	s := &transcript{out: out, parser: ansi.NewParser()}
	line := false
	row := 1
	newline := func() {
		s.text.WriteByte('\n')
		line = false
		row++
	}
	s.parser.SetHandler(ansi.Handler{
		Print: func(r rune) { s.text.WriteRune(r); line = true },
		Execute: func(b byte) {
			switch b {
			case '\n':
				newline()
			case '\t':
				s.text.WriteByte(b)
				line = true
			}
		},
		HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
			if cmd == 'H' {
				first, _, _ := params.Param(0, 1)
				if line && first != row {
					newline()
				}
				row = first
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
