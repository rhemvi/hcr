package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

func SocketPath() (string, error) {
	session := strings.TrimSpace(os.Getenv("HC_SESSION"))
	if session == "" {
		session = "default"
	}
	if session == "." || session == ".." || strings.ContainsAny(session, `/\:*?"<>|`) || strings.IndexFunc(session, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("invalid HC_SESSION %q: use a folder name without control characters or path separators", session)
	}
	if socket := os.Getenv("HC_SOCKET"); socket != "" {
		return socket, nil
	}

	configHome, err := xdgHome("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	configPath := filepath.Join(configHome, "herdr-core", "config.toml")
	var config map[string]toml.Primitive
	metadata, err := toml.DecodeFile(configPath, &config)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read Core config %s: %w", configPath, err)
	}
	if value, ok := config["socket"]; ok {
		var socket string
		if err := metadata.PrimitiveDecode(value, &socket); err != nil {
			return "", fmt.Errorf("invalid socket in %s: %w", configPath, err)
		}
		if socket == "" {
			return "", fmt.Errorf("empty socket in %s: supply a socket path or remove the key", configPath)
		}
		return socket, nil
	}

	return sessionSocket(session, filepath.Join("/run/user", strconv.Itoa(os.Getuid())))
}

func sessionSocket(session, userRuntime string) (string, error) {
	filename := session + ".sock"
	if runtime := os.Getenv("XDG_RUNTIME_DIR"); runtime != "" {
		return filepath.Join(runtime, "herdr-core", filename), nil
	}
	if info, err := os.Stat(userRuntime); err == nil && info.IsDir() {
		return filepath.Join(userRuntime, "herdr-core", filename), nil
	}
	stateHome, err := xdgHome("XDG_STATE_HOME", ".local/state")
	if err != nil {
		return "", err
	}
	return filepath.Join(stateHome, "herdr-core", session, filename), nil
}

func xdgHome(variable, fallback string) (string, error) {
	if path := os.Getenv(variable); path != "" {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", variable, err)
	}
	return filepath.Join(home, fallback), nil
}
