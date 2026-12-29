package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/smnsjas/go-psrpcore/cmd/internal/psrpcli"
)

func TestPowerShellScenarios(t *testing.T) {
	if _, err := psrpcli.PowerShellPath(); err != nil {
		if os.Getenv("PWSH_PATH") != "" {
			t.Fatal(err)
		}
		t.Skip("pwsh is unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if err := run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMissingPowerShellFails(t *testing.T) {
	t.Setenv("PWSH_PATH", t.TempDir()+"/missing-executable")
	if err := run(t.Context()); err == nil {
		t.Error("missing executable reported success")
	}
}
