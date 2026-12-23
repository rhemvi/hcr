package main

import (
	"context"
	"os"

	"github.com/go-task/task/v3/cli"
)

func main() {
	opts := cli.Options{InterceptSignals: true}
	in, err := cli.Parse(os.Args[1:], opts)
	if err == nil {
		err = in.Run(context.Background(), opts)
	}
	os.Exit(in.Report(err))
}
