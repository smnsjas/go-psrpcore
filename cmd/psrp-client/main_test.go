package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/smnsjas/go-psrpcore/cmd/internal/psrpcli"
)

func TestPowerShellGetDate(t *testing.T) {
	path, err := psrpcli.PowerShellPath()
	if err != nil {
		if os.Getenv("PWSH_PATH") != "" {
			t.Fatal(err)
		}
		t.Skip("pwsh is unavailable")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	var stdout bytes.Buffer
	if runErr := run(ctx, path, nil, &stdout); runErr != nil {
		t.Fatal(runErr)
	}
	text := strings.TrimSpace(stdout.String())
	date, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatalf("expected one PowerShell DateTime: %v", err)
	}
	if date.Before(start.Add(-time.Second)) || date.After(time.Now().Add(time.Second)) {
		t.Fatal("returned date falls outside the command execution interval")
	}
}
