package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

const (
	coreVersion     = "0.1.23"
	installerURL    = "https://raw.githubusercontent.com/herdrdev/herdr-core/d21484342a1431b018f41e753b328ad049983649/distribution/install.sh"
	installerSHA256 = "9d29a920d796d11b00fde9ab0958b616179d88acc25edf0fde8b574bde0227d2"
	installHelp     = "install Herdr Core from https://github.com/herdrdev/herdr-core#install and run 'hc server start'"
)

type coreSetup struct {
	question string
	help     string
	run      func() error
}

func ensureCore(ctx context.Context, socket string) error {
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err == nil {
		conn.Close()
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("connect to Herdr Core: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	setup := planCore(ctx, filepath.Join(home, ".local", "bin"))
	return setup.prompt(ctx, os.Stdin, os.Stderr)
}

func planCore(ctx context.Context, bin string) coreSetup {
	for _, name := range []string{"herdr-core", "hc", filepath.Join(bin, "herdr-core"), filepath.Join(bin, "hc")} {
		if path, err := exec.LookPath(name); err == nil {
			return coreSetup{
				question: fmt.Sprintf("Herdr Core is stopped. Start it with %q server start?", path),
				help:     fmt.Sprintf("Herdr Core is stopped. Run %q server start", path),
				run:      func() error { return startCore(ctx, path) },
			}
		}
	}
	return coreSetup{
		question: fmt.Sprintf("Herdr Core (hc) was not found. Run Herdr's official installer for %s in ~/.local/bin and start Core?", coreVersion),
		help:     installHelp,
		run:      func() error { return installCore(ctx, bin) },
	}
}

func (setup coreSetup) prompt(ctx context.Context, in, out *os.File) error {
	if !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return errors.New(setup.help)
	}
	return setup.offer(ctx, in, out)
}

func (setup coreSetup) offer(ctx context.Context, in io.Reader, out io.Writer) error {
	fmt.Fprint(out, setup.question, " [y/N] ")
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
			return errors.New(setup.help)
		}
	}
	if err := setup.run(); err != nil {
		return fmt.Errorf("failed to set up Herdr Core: %w\n%s", err, setup.help)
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
	return startCore(ctx, filepath.Join(bin, "herdr-core"))
}

func startCore(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := exec.CommandContext(ctx, path, "server", "start")
	start.Stderr = os.Stderr
	if err := start.Run(); err != nil {
		return fmt.Errorf("start server: %w", err)
	}
	return nil
}
