package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"
)

const (
	coreVersion     = "0.1.23"
	installerURL    = "https://raw.githubusercontent.com/herdrdev/herdr-core/d21484342a1431b018f41e753b328ad049983649/distribution/install.sh"
	installerSHA256 = "9d29a920d796d11b00fde9ab0958b616179d88acc25edf0fde8b574bde0227d2"
	installHelp     = "install Herdr Core from https://github.com/herdrdev/herdr-core#install and run 'hc server start'"
)

func ensureCore(ctx context.Context, socket string) error {
	if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, name := range []string{"hc", "herdr-core"} {
		if _, err := exec.LookPath(name); err == nil {
			return nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	bin := filepath.Join(home, ".local", "bin")
	for _, name := range []string{filepath.Join(bin, "herdr-core"), filepath.Join(bin, "hc")} {
		if _, err := exec.LookPath(name); err == nil {
			return nil
		}
	}
	return promptCore(ctx, os.Stdin, os.Stderr, bin)
}

func promptCore(ctx context.Context, in, out *os.File, bin string) error {
	if !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return errors.New("cannot find Herdr Core (hc): " + installHelp)
	}
	return offerCore(ctx, in, out, func() error { return installCore(ctx, bin) })
}

func offerCore(ctx context.Context, in io.Reader, out io.Writer, install func() error) error {
	fmt.Fprintf(out, "Herdr Core (hc) was not found. Run Herdr's official installer for %s in ~/.local/bin and start Core? [y/N] ", coreVersion)
	answer := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil {
			line = ""
		}
		answer <- strings.ToLower(strings.TrimSpace(line))
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case reply := <-answer:
		if reply != "y" && reply != "yes" {
			return errors.New(installHelp)
		}
	}
	if err := install(); err != nil {
		return fmt.Errorf("failed to set up Herdr Core: %w\n%s", err, installHelp)
	}
	return nil
}

func installCore(ctx context.Context, bin string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	download := exec.CommandContext(ctx, "curl", "-q", "-fsSL", "--proto", "=https", installerURL)
	download.Stderr = os.Stderr
	script, err := download.Output()
	if err != nil {
		return fmt.Errorf("download installer: %w", err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(script)) != installerSHA256 {
		return errors.New("installer checksum mismatch")
	}
	installer := exec.CommandContext(ctx, "/bin/sh")
	installer.Stdin = bytes.NewReader(script)
	installer.Stdout, installer.Stderr = os.Stderr, os.Stderr
	installer.Env = append(os.Environ(), "HC_VERSION="+coreVersion, "HC_INSTALL_DIR="+bin, "HERDR_RELEASES_URL=https://releases.herdr.dev", "HC_BUNDLE_ONLY=0")
	if err := installer.Run(); err != nil {
		return fmt.Errorf("install hc: %w", err)
	}
	start := exec.CommandContext(ctx, filepath.Join(bin, "herdr-core"), "server", "start")
	start.Stderr = os.Stderr
	if err := start.Run(); err != nil {
		return fmt.Errorf("start server: %w", err)
	}
	return nil
}
