package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSocketPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HC_SOCKET", "")
	t.Setenv("HC_SESSION", " \t ")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "/runtime")
	check := func(want string) {
		t.Helper()
		got, err := SocketPath()
		if err != nil || got != want {
			t.Fatalf("SocketPath() = %q, %v; want %q", got, err, want)
		}
	}
	check("/runtime/herdr-core/default.sock")
	t.Setenv("HC_SESSION", " test session \n")
	check("/runtime/herdr-core/test session.sock")

	configDir := filepath.Join(home, ".config", "herdr-core")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(configDir, "config.toml")
	if err := os.WriteFile(config, []byte("socket = './configured.sock'\n[other]\nkey = true"), 0600); err != nil {
		t.Fatal(err)
	}
	check("./configured.sock")

	t.Setenv("XDG_CONFIG_HOME", home)
	configDir = filepath.Join(home, "herdr-core")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	config = filepath.Join(configDir, "config.toml")
	if err := os.WriteFile(config, []byte("[other]\nsocket = 'nested.sock'"), 0600); err != nil {
		t.Fatal(err)
	}
	check("/runtime/herdr-core/test session.sock")
	for _, invalid := range []string{"broken = [", "socket = 42", "socket = ''"} {
		if err := os.WriteFile(config, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := SocketPath(); err == nil || !strings.Contains(err.Error(), config) {
			t.Errorf("config %q: expected error naming %s, got %v", invalid, config, err)
		}
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := SocketPath(); err == nil || !strings.Contains(err.Error(), config) {
		t.Errorf("expected unreadable config error naming %s, got %v", config, err)
	}
	t.Setenv("HC_SOCKET", " ./relative.sock ")
	check(" ./relative.sock ")
}

func TestInvalidSessionEvenWithOverride(t *testing.T) {
	t.Setenv("HC_SOCKET", "override.sock")
	invalid := []string{" . ", "..", "a\tb", "a\u0081b"}
	for _, forbidden := range `/\:*?"<>|` {
		invalid = append(invalid, "a"+string(forbidden)+"b")
	}
	for _, session := range invalid {
		t.Setenv("HC_SESSION", session)
		if _, err := SocketPath(); err == nil || !strings.Contains(err.Error(), "HC_SESSION") {
			t.Errorf("expected HC_SESSION error for %q, got %v", session, err)
		}
	}
}

func TestSessionSocketFallback(t *testing.T) {
	userRuntime := t.TempDir()
	t.Setenv("HOME", "/home/example")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("XDG_STATE_HOME", "/state")
	check := func(runtime, want string) {
		t.Helper()
		got, err := sessionSocket("demo", runtime)
		if err != nil || got != want {
			t.Fatalf("sessionSocket() = %q, %v; want %q", got, err, want)
		}
	}
	check(userRuntime, filepath.Join(userRuntime, "herdr-core", "demo.sock"))
	missing := filepath.Join(userRuntime, "missing")
	check(missing, "/state/herdr-core/demo/demo.sock")
	t.Setenv("XDG_STATE_HOME", "")
	if err := os.WriteFile(missing, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(missing, "/home/example/.local/state/herdr-core/demo/demo.sock")
}
