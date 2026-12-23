package core

import (
	"strings"
	"testing"
)

func TestTranscript(t *testing.T) {
	var out strings.Builder
	w := Transcript(&out)
	for _, frame := range []string{"\x18\x1b[?10", "04l\x1b[H\x1b[2Jtask: build\x1b[2;1H", "\x1b[32mhello\x1b[0m\r\n"} {
		if _, err := w.Write([]byte(frame)); err != nil {
			t.Fatal(err)
		}
	}
	if out.String() != "task: build\nhello\n" {
		t.Fatalf("got %q", out.String())
	}
}
