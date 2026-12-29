// Package main is the PSRP client entrypoint.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"time"

	"github.com/smnsjas/go-psrpcore/cmd/internal/psrpcli"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/serialization"
)

func run(ctx context.Context, path string, logger *slog.Logger, stdout io.Writer) (err error) {
	session, err := psrpcli.Open(ctx, path, 1, logger)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	pl, err := session.Pool.CreatePipelineBuilder()
	if err != nil {
		return fmt.Errorf("create Get-Date pipeline: %w", err)
	}
	pl.AddCommand("Get-Date", false).SetNoInput(true)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	result, err := psrpcli.RunPipeline(ctx, pl)
	if err != nil {
		return fmt.Errorf("run Get-Date: %w", err)
	}
	if result.Err != nil {
		return fmt.Errorf("Get-Date pipeline: %w", result.Err)
	}
	if result.State != pipeline.StateCompleted || len(result.Errors) != 0 || len(result.Output) != 1 {
		return fmt.Errorf("Get-Date returned state %s, %d output objects and %d error records",
			result.State, len(result.Output), len(result.Errors))
	}
	d := serialization.NewDeserializer()
	defer d.Close()
	values, err := d.Deserialize(result.Output[0])
	if err != nil {
		return fmt.Errorf("decode Get-Date result: %w", err)
	}
	if len(values) != 1 {
		return fmt.Errorf("Get-Date returned %d values", len(values))
	}
	value := values[0]
	if wrapped, ok := value.(*serialization.PSObject); ok {
		value = wrapped.Value
	}
	date, ok := value.(time.Time)
	if !ok {
		return fmt.Errorf("Get-Date returned %T, want a DateTime", value)
	}
	_, err = fmt.Fprintln(stdout, date.Format(time.RFC3339Nano))
	return err
}

func main() {
	debug := flag.Bool("debug", false, "Enable debug logging")
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	var logger *slog.Logger
	if *debug {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	path, err := psrpcli.PowerShellPath()
	if err == nil {
		err = run(ctx, path, logger, os.Stdout)
	}
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
