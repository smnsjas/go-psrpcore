package psrpcli

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/runspace"
	"github.com/smnsjas/go-psrpcore/serialization"
)

func TestPowerShellPoolControls(t *testing.T) {
	path, err := PowerShellPath()
	if err != nil {
		t.Skipf("pwsh unavailable: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	session, err := Open(ctx, path, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession(t, session)
	checkPoolControls(ctx, t, session.Pool)
}

func checkPoolControls(ctx context.Context, t *testing.T, pool *runspace.Pool) {
	t.Helper()
	if ok, err := pool.UpdateMaxRunspaces(ctx, 2); err != nil || !ok {
		t.Fatalf("raise maximum: accepted=%t, err=%v", ok, err)
	}
	if ok, err := pool.UpdateMinRunspaces(ctx, 2); err != nil || !ok {
		t.Fatalf("raise minimum: accepted=%t, err=%v", ok, err)
	}
	if n, err := pool.QueryAvailableRunspaces(ctx); err != nil || n != 2 {
		t.Fatalf("available after resize = %d, %v", n, err)
	}
	if ok, err := pool.UpdateMinRunspaces(ctx, 1); err != nil || !ok {
		t.Fatalf("restore minimum: accepted=%t, err=%v", ok, err)
	}
	if ok, err := pool.UpdateMaxRunspaces(ctx, 1); err != nil || !ok {
		t.Fatalf("restore maximum: accepted=%t, err=%v", ok, err)
	}
	if ok, err := pool.ResetRunspaceState(ctx); err != nil || !ok {
		t.Fatalf("reset: accepted=%t, err=%v", ok, err)
	}
	if n, err := pool.QueryAvailableRunspaces(ctx); err != nil || n != 1 {
		t.Fatalf("available after reset = %d, %v", n, err)
	}
}

func TestPowerShellMetadataAndStop(t *testing.T) {
	path, err := PowerShellPath()
	if err != nil {
		t.Skipf("pwsh unavailable: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	session, err := Open(ctx, path, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession(t, session)

	t.Run("availability", func(t *testing.T) {
		for range 2 {
			count, err := session.Pool.QueryAvailableRunspaces(ctx)
			if err != nil || count != 1 {
				t.Fatalf("idle availability = %d, %v", count, err)
			}
		}
	})

	t.Run("metadata", func(t *testing.T) {
		commands, err := session.Pool.GetCommandMetadata(ctx, []string{dateCommand})
		if err != nil {
			t.Fatal(err)
		}
		if len(commands) != 1 {
			t.Fatalf("metadata returned %d commands, want 1", len(commands))
		}
		assertDateMetadata(t, commands[0])
	})
	t.Run("filtered metadata", func(t *testing.T) {
		commands, err := session.Pool.QueryCommandMetadata(ctx, runspace.MetadataQuery{
			Names: []string{dateCommand}, Namespaces: []string{"Microsoft.PowerShell.Utility"},
			CommandType: new(int32(8)), Arguments: []any{"2026-01-01"},
		})
		if err != nil || len(commands) != 1 {
			t.Fatalf("filtered metadata returned %d commands: %v", len(commands), err)
		}
		assertDateMetadata(t, commands[0])
	})
	t.Run("stop", func(t *testing.T) {
		assertPowerShellStop(ctx, t, session)
	})
	t.Run("forwarded event", func(t *testing.T) {
		assertForwardedEvent(ctx, t, session)
	})
}

const dateCommand = "Get-Date"

func assertDateMetadata(t *testing.T, cmd *objects.CommandMetadata) {
	t.Helper()
	if cmd.Name != dateCommand || cmd.CommandType != 8 || cmd.Parameters["Date"].Type != "System.DateTime" {
		t.Fatalf("unexpected command metadata: %+v", cmd)
	}
	if cmd.HelpURI == nil || *cmd.HelpURI == "" || !slices.Contains(cmd.OutputTypes, "System.DateTime") {
		t.Fatalf("missing Get-Date documentation or output types: %+v", cmd)
	}
	verbose := cmd.Parameters["Verbose"]
	if !verbose.SwitchParameter || verbose.IsDynamic || !slices.Contains(verbose.Aliases, "vb") {
		t.Fatalf("unexpected Verbose metadata: %+v", verbose)
	}
}

func assertForwardedEvent(ctx context.Context, t *testing.T, session *Session) {
	t.Helper()
	events := session.Pool.UserEvents()
	const script = `Register-EngineEvent -SourceIdentifier PSRPTestEvent -Forward
New-Event -SourceIdentifier PSRPTestEvent -MessageData 'forwarded-data' | Out-Null`
	pl, err := session.Pool.CreatePipeline(script)
	if err != nil {
		t.Fatal(err)
	}
	pl.SetNoInput(true)
	if err := pl.Invoke(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case event, ok := <-events:
		if !ok || !bytes.Contains(event.Data, []byte("PSRPTestEvent")) || !bytes.Contains(event.Data, []byte("forwarded-data")) {
			t.Fatal("missing forwarded event data")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-pl.Done():
		if err := pl.Wait(); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func assertPowerShellStop(ctx context.Context, t *testing.T, session *Session) {
	t.Helper()
	pl, err := session.Pool.CreatePipelineBuilder()
	if err != nil {
		t.Fatal(err)
	}
	pl.AddCommand(`'started'; Start-Sleep -Seconds 60; 'finished'`, true).SetNoInput(true)
	if err := pl.Invoke(ctx); err != nil {
		t.Fatal(err)
	}
	deser := serialization.NewDeserializer()
	defer deser.Close()
	select {
	case out, ok := <-pl.Output():
		if !ok {
			t.Fatalf("sleep pipeline terminated before running: %s (%v)", pl.State(), pl.Wait())
		}
		values, err := deser.Deserialize(out.Data)
		if err != nil || len(values) != 1 || values[0] != "started" {
			t.Fatalf("sleep pipeline did not report that it started: %v (%v)", values, err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := pl.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pl.Done():
		if pl.State() != pipeline.StateStopped || pl.Wait() != nil {
			t.Fatalf("stop ended in state %s (%v)", pl.State(), pl.Wait())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
