package core

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type ExecResult struct {
	Code      *int   `json:"code"`
	Signal    *int   `json:"signal"`
	Stdout    []byte `json:"stdout"`
	Stderr    []byte `json:"stderr"`
	TimedOut  bool   `json:"timed_out"`
	Truncated bool   `json:"truncated"`
}

// Exec sends an argument vector without a shell or any of the caller's environment.
func (c Client) Exec(ctx context.Context, on, cwd string, argv []string) (ExecResult, error) {
	if on == "" || len(argv) == 0 || argv[0] == "" {
		return ExecResult{}, errors.New("machine.exec requires a machine and program")
	}
	const limit = 30
	params := struct {
		On      string   `json:"on"`
		CWD     string   `json:"cwd,omitempty"`
		Argv    []string `json:"argv"`
		Timeout int      `json:"timeout"`
	}{on, cwd, argv, limit}
	result, err := call[ExecResult](ctx, c, "machine.exec", params, limit*time.Second+queryTimeout)
	if err != nil {
		return ExecResult{}, err
	}
	switch {
	case result.TimedOut:
		return result, fmt.Errorf("machine.exec timed out after %ds", limit)
	case result.Signal != nil:
		return result, fmt.Errorf("machine.exec terminated by signal %d", *result.Signal)
	case result.Truncated:
		return result, errors.New("machine.exec output was truncated")
	case result.Code == nil:
		return result, errors.New("machine.exec missing exit code")
	}
	return result, nil
}

// Verify which Core session a command on the destination would submit to.
func (c Client) Identity(ctx context.Context) (string, error) {
	type identity struct {
		Core struct {
			ID string `json:"id"`
		} `json:"core"`
	}
	result, err := call[identity](ctx, c, "hello", struct{}{}, queryTimeout)
	if err != nil {
		return "", err
	}

	if result.Core.ID == "" {
		return "", errors.New("hello missing core ID")
	}
	return result.Core.ID, nil
}
