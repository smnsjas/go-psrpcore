// Package main runs an extended test suite against local PowerShell.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/smnsjas/go-psrpcore/cmd/internal/psrpcli"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/runspace"
	"github.com/smnsjas/go-psrpcore/serialization"
)

type scenario struct {
	name       string
	command    string
	script     bool
	parameters map[string]any
	state      pipeline.State
	outputs    int
	errors     int
	contains   string
}

func checkScenario(ctx context.Context, pool *runspace.Pool, tc scenario) error {
	pl, err := pool.CreatePipelineBuilder()
	if err != nil {
		return fmt.Errorf("create pipeline: %w", err)
	}
	pl.AddCommand(tc.command, tc.script).SetNoInput(true)
	for name, value := range tc.parameters {
		pl.AddParameter(name, value)
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result, err := psrpcli.RunPipeline(ctx, pl)
	if err != nil {
		return err
	}
	if result.State != tc.state {
		return errors.Join(fmt.Errorf("pipeline state = %s, want %s", result.State, tc.state), result.Err)
	}
	if (result.Err != nil) != (tc.state == pipeline.StateFailed) {
		return errors.Join(fmt.Errorf("unexpected pipeline terminal error status"), result.Err)
	}
	if len(result.Output) != tc.outputs || len(result.Errors) != tc.errors {
		return fmt.Errorf("got %d output values and %d error records, want %d and %d",
			len(result.Output), len(result.Errors), tc.outputs, tc.errors)
	}
	if tc.contains != "" {
		d := serialization.NewDeserializer()
		defer d.Close()
		values, err := d.Deserialize(result.Output[0])
		if err != nil {
			return fmt.Errorf("decode pipeline output: %w", err)
		}
		if len(values) != 1 {
			return fmt.Errorf("expected one decoded value, got %d", len(values))
		}
		output, ok := values[0].(string)
		if !ok || !strings.Contains(output, tc.contains) {
			return fmt.Errorf("pipeline output did not contain the expected value")
		}
	}
	return nil
}

func checkConcurrent(ctx context.Context, pool *runspace.Pool) error {
	scenarios := []scenario{
		{name: "Concurrent pipeline 1", command: "Start-Sleep -Milliseconds 500; 'Pipeline1-Done'",
			script: true, state: pipeline.StateCompleted, outputs: 1, contains: "Pipeline1-Done"},
		{name: "Concurrent pipeline 2", command: "'Pipeline2-Done'",
			script: true, state: pipeline.StateCompleted, outputs: 1, contains: "Pipeline2-Done"},
	}
	errs := make([]error, len(scenarios))
	var wg sync.WaitGroup
	for i, tc := range scenarios {
		wg.Go(func() {
			if err := checkScenario(ctx, pool, tc); err != nil {
				errs[i] = fmt.Errorf("%s: %w", tc.name, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func run(ctx context.Context) (err error) {
	path, err := psrpcli.PowerShellPath()
	if err != nil {
		return err
	}
	session, err := psrpcli.Open(ctx, path, 2, nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	const getDate = "Get-Date"
	const greeting = "Hello from Go PSRP Client!"
	const inputObject = "InputObject"
	const writeOutput = "Write-Output"
	scenarios := []scenario{
		{name: getDate, command: getDate, state: pipeline.StateCompleted, outputs: 1},
		{name: "Complex objects", command: "1..3 | ForEach-Object { [pscustomobject]@{ Name='Example'; Id=$_ } }",
			script: true, state: pipeline.StateCompleted, outputs: 3},
		{name: "Nested hashtable", command: "@{Name='Test'; Value=123; Nested=@{Inner='Data'}}",
			script: true, state: pipeline.StateCompleted, outputs: 1},
		{name: "Command parameter", command: writeOutput, parameters: map[string]any{inputObject: greeting},
			state: pipeline.StateCompleted, outputs: 1, contains: greeting},
		{name: "Multiple outputs", command: "1..5 | ForEach-Object { \"Item $_\" }",
			script: true, state: pipeline.StateCompleted, outputs: 5, contains: "Item 1"},
		{name: "Fragmented output", command: "'prefix-' + ('X' * 131072) + '-suffix'",
			script: true, state: pipeline.StateCompleted, outputs: 1,
			contains: "prefix-" + strings.Repeat("X", 131072) + "-suffix"},
		{name: "Nonterminating error", command: "Write-Error 'Expected test error' -ErrorAction Continue",
			script: true, state: pipeline.StateCompleted, errors: 1},
		{name: "Terminating error", command: "throw 'Expected test exception'",
			script: true, state: pipeline.StateFailed},
		{name: "Environment variable", command: "if ($env:HOME) { $env:HOME } else { $env:USERPROFILE }",
			script: true, state: pipeline.StateCompleted, outputs: 1},
		{name: "Boolean switch", command: writeOutput,
			parameters: map[string]any{inputObject: []int{1, 2, 3}, "NoEnumerate": true},
			state:      pipeline.StateCompleted, outputs: 1},
		{name: "Array processing", command: "@(1, 2, 3) | ForEach-Object { $_ * 2 }",
			script: true, state: pipeline.StateCompleted, outputs: 3},
		{name: "JSON output", command: "@{Status='OK'; Count=42} | ConvertTo-Json",
			script: true, state: pipeline.StateCompleted, outputs: 1, contains: "\"Status\": \"OK\""},
	}

	var failures []error
	for _, tc := range scenarios {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if err := checkScenario(ctx, session.Pool, tc); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", tc.name, err))
			fmt.Printf("FAIL %s\n", tc.name)
		} else {
			fmt.Printf("PASS %s\n", tc.name)
		}
	}
	if ctx.Err() == nil {
		if err := checkConcurrent(ctx, session.Pool); err != nil {
			failures = append(failures, err)
			fmt.Println("FAIL Concurrent pipelines")
		} else {
			fmt.Println("PASS Concurrent pipelines")
		}
	}
	return errors.Join(failures...)
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
