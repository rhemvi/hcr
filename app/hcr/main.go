package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/rhemvi/hcr/business/runner"
	"github.com/rhemvi/hcr/foundation/core"
	"mvdan.cc/sh/v3/interp"
)

const coreVersion = "0.1.23"

func main() {
	if err := run(); err != nil {
		if code, ok := errors.AsType[interp.ExitStatus](err); ok {
			os.Exit(int(code))
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) == 2 && os.Args[1] == "__shell" {
		return runner.Shell(ctx)
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	if len(os.Args) == 2 && os.Args[1] == "__coordinate" {
		client, err := coreClient()
		if err != nil {
			return err
		}
		return runner.Coordinate(ctx, client, binary)
	}
	return runCLI(ctx, os.Args[1:], func() (core.Client, error) {
		client, err := coreClient()
		if err != nil || len(os.Args) > 1 && os.Args[1] == "doctor" {
			return client, err
		}
		return client, ensureCore(ctx, client.Socket)
	}, binary)
}

func coreClient() (core.Client, error) {
	socket, err := core.SocketPath()
	if err != nil {
		return core.Client{}, err
	}
	socket, err = filepath.Abs(socket)
	return core.Client{Socket: socket}, err
}
