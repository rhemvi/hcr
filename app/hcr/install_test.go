package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfferCore(t *testing.T) {
	for _, tc := range []struct {
		input   string
		install bool
	}{
		{"y\n", true}, {" YES \n", true}, {"n\n", false}, {"\n", false}, {"", false}, {"yes", false}, {"maybe\n", false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			var prompt strings.Builder
			called := false
			setup := coreSetup{run: func() error { called = true; return nil }}
			err := setup.offer(t.Context(), strings.NewReader(tc.input), &prompt)
			if called != tc.install || (err == nil) != tc.install || !strings.Contains(prompt.String(), "[y/N]") {
				t.Fatalf("called=%v prompt=%q err=%v", called, prompt.String(), err)
			}
		})
	}
}

func TestCoreSetupFailure(t *testing.T) {
	failure := errors.New("download failed")
	setup := coreSetup{help: installHelp, run: func() error { return failure }}
	err := setup.offer(t.Context(), strings.NewReader("yes\n"), &strings.Builder{})
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), installHelp) {
		t.Fatal(err)
	}
}

func TestCoreRedirectedInput(t *testing.T) {
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := w.WriteString("yes\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	t.Setenv("PATH", t.TempDir())
	if err := planCore(t.Context(), t.TempDir()).prompt(t.Context(), in, os.Stderr); err == nil || !strings.Contains(err.Error(), installHelp) {
		t.Fatal(err)
	}
	data := make([]byte, 4)
	if _, err := in.Read(data); err != nil || string(data) != "yes\n" {
		t.Fatalf("input consumed: %q, %v", data, err)
	}
}

func TestOfferStartInstalledCore(t *testing.T) {
	for _, name := range []string{"hc", "herdr-core", ".local/bin/herdr-core", ".local/bin/hc"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home)
			path := filepath.Join(home, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$@\" >> \"$HOME/calls\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			setup := planCore(t.Context(), filepath.Join(home, ".local", "bin"))
			if !strings.Contains(setup.question, "server start") {
				t.Fatal(setup.question)
			}
			if err := setup.offer(t.Context(), strings.NewReader("n\n"), &strings.Builder{}); err == nil {
				t.Fatal("expected decline")
			}
			if err := setup.offer(t.Context(), strings.NewReader("yes\n"), &strings.Builder{}); err != nil {
				t.Fatal(err)
			}
			calls, err := os.ReadFile(filepath.Join(home, "calls"))
			if string(calls) != "server start\n" || err != nil {
				t.Fatalf("calls=%q err=%v", calls, err)
			}

		})
	}
}

func TestYesOnlyStartsInstalledCore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	socket := filepath.Join(home, "missing.sock")
	if err := os.WriteFile(filepath.Join(home, "hc"), []byte("#!/bin/sh\necho \"$@\" > \"$HOME/calls\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureCore(t.Context(), socket, true); err != nil {
		t.Fatal(err)
	}
	if calls, err := os.ReadFile(filepath.Join(home, "calls")); err != nil || string(calls) != "server start\n" {
		t.Fatalf("calls=%q err=%v", calls, err)
	}
}

func TestRejectUnverifiedInstaller(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte("#!/bin/sh\necho 'exit 0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := installCore(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatal(err)
	}
}

func TestCoreListening(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("PATH", t.TempDir())
	if err := ensureCore(t.Context(), socket, false); err != nil {
		t.Fatal(err)
	}
}
