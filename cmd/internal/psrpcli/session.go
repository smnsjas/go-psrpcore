// Package psrpcli runs a disposable local PowerShell server for the example clients.
package psrpcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/outofproc"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/runspace"
)

const isWindows = runtime.GOOS == "windows"

// PowerShellPath resolves PWSH_PATH or falls back to searching PATH.
func PowerShellPath() (string, error) {
	name := os.Getenv("PWSH_PATH")
	if name == "" {
		name = "pwsh"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("resolve PowerShell using PWSH_PATH or PATH: %w", err)
	}
	return path, nil
}

// Session owns a disposable local PowerShell child and its runspace pool.
type Session struct {
	Pool    *runspace.Pool
	adapter *outofproc.Adapter
	cmd     *exec.Cmd
	stdin   io.WriteCloser
}

// Open starts a local PowerShell process and opens its runspace pool.
func Open(ctx context.Context, path string, maxRunspaces int, logger *slog.Logger) (*Session, error) {
	return openWithHost(ctx, path, maxRunspaces, logger, host.NewNullHost())
}

func openWithHost(
	ctx context.Context, path string, maxRunspaces int, logger *slog.Logger, h host.Host,
) (*Session, error) {
	mode := "-SSHServerMode"
	if isWindows && strings.EqualFold(filepath.Base(path), "powershell.exe") {
		mode = "-ServerMode"
	}
	cmd := exec.Command(path, "-NoLogo", "-NoProfile", mode)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("create PowerShell stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("create PowerShell stdout pipe: %w", err), stdin.Close())
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start PowerShell: %w", err)
	}

	id := uuid.New()
	adapter := outofproc.NewAdapter(outofproc.NewTransportWithOwnedReader(stdout, stdin), id)
	pool := runspace.New(adapter, id)
	session := &Session{Pool: pool, adapter: adapter, cmd: cmd, stdin: stdin}
	if err := configurePool(pool, maxRunspaces, logger, h); err != nil {
		return nil, errors.Join(err, session.closeProcess())
	}

	openCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := pool.Open(openCtx); err != nil {
		return nil, errors.Join(fmt.Errorf("open PowerShell runspace: %w", err), session.closeProcess())
	}
	return session, nil
}

func configurePool(pool *runspace.Pool, maxRunspaces int, logger *slog.Logger, h host.Host) error {
	if err := pool.SetHost(h); err != nil {
		return err
	}
	if logger != nil {
		if err := pool.SetSlogLogger(logger); err != nil {
			return err
		}
	}
	return pool.SetMaxRunspaces(maxRunspaces)
}

// Close completes the remoting close exchange and reaps the child.
func (s *Session) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	poolErr := s.Pool.Close(ctx)
	return errors.Join(poolErr, s.closeProcess())
}

func (s *Session) closeProcess() error {
	// PowerShell keeps stdin open after CloseAck. Terminate the disposable
	// child first so a pending stdout read can finish before we join it.
	killErr := s.cmd.Process.Kill()
	readerErr := s.adapter.Close()
	stdinErr := s.stdin.Close()
	if errors.Is(stdinErr, os.ErrClosed) {
		stdinErr = nil
	}
	exit := make(chan error, 1)
	go func() { exit <- s.cmd.Wait() }()

	var exitErr error
	select {
	case exitErr = <-exit:
		var status *exec.ExitError
		if killErr == nil && errors.As(exitErr, &status) &&
			(status.ExitCode() == -1 || (isWindows && status.ExitCode() == 1)) {
			exitErr = nil // The process ended from this call's termination.
		}
	case <-time.After(5 * time.Second):
		exitErr = errors.New("timed out reaping PowerShell process")
	}
	if errors.Is(killErr, os.ErrProcessDone) {
		killErr = nil
	}
	return errors.Join(readerErr, stdinErr, killErr, exitErr)
}

// PipelineResult contains the closed output and error streams and final state.
type PipelineResult struct {
	Output [][]byte
	Errors [][]byte
	State  pipeline.State
	Err    error
}

// RunPipeline invokes a pipeline while draining both result streams, joins the
// receiver, and returns the confirmed terminal state.
func RunPipeline(ctx context.Context, pl *pipeline.Pipeline) (PipelineResult, error) {
	results := make(chan PipelineResult, 1)
	go func() {
		var result PipelineResult
		output, errs := pl.Output(), pl.Error()
		for output != nil || errs != nil {
			select {
			case msg, ok := <-output:
				if ok {
					result.Output = append(result.Output, msg.Data)
				} else {
					output = nil
				}
			case msg, ok := <-errs:
				if ok {
					result.Errors = append(result.Errors, msg.Data)
				} else {
					errs = nil
				}
			}
		}
		results <- result
	}()

	invokeErr := pl.Invoke(ctx)
	if invokeErr != nil {
		pl.Fail(invokeErr)
	}
	var waitErr error
	select {
	case <-pl.Done():
	case <-ctx.Done():
		select {
		case <-pl.Done():
		default:
			waitErr = ctx.Err()
			pl.Fail(waitErr)
		}
	}
	result := <-results
	result.State = pl.State()
	result.Err = pl.Wait()
	return result, errors.Join(invokeErr, waitErr)
}
