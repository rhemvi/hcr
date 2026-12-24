package main

import (
	"errors"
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
			err := offerCore(t.Context(), strings.NewReader(tc.input), &prompt, func() error { called = true; return nil })
			if called != tc.install || (err == nil) != tc.install || !strings.Contains(prompt.String(), "[y/N]") {
				t.Fatalf("called=%v prompt=%q err=%v", called, prompt.String(), err)
			}
		})
	}
}

func TestCoreSetupFailure(t *testing.T) {
	failure := errors.New("download failed")
	err := offerCore(t.Context(), strings.NewReader("yes\n"), &strings.Builder{}, func() error { return failure })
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
	if err := promptCore(t.Context(), in, os.Stderr, t.TempDir()); err == nil || !strings.Contains(err.Error(), installHelp) {
		t.Fatal(err)
	}
	data := make([]byte, 4)
	if _, err := in.Read(data); err != nil || string(data) != "yes\n" {
		t.Fatalf("input consumed: %q, %v", data, err)
	}
}

func TestCoreAlreadyAvailable(t *testing.T) {
	for _, name := range []string{"hc", "herdr-core", ".local/bin/herdr-core", "socket"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home)
			path := filepath.Join(home, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0700); err != nil {
				t.Fatal(err)
			}
			if err := ensureCore(t.Context(), filepath.Join(home, "socket")); err != nil {
				t.Fatal(err)
			}
		})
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
