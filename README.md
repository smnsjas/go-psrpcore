# go-psrpcore

<!-- markdownlint-disable MD013 -->
[![Go Reference](https://pkg.go.dev/badge/github.com/smnsjas/go-psrpcore.svg)](https://pkg.go.dev/github.com/smnsjas/go-psrpcore)
[![Go Report Card](https://goreportcard.com/badge/github.com/smnsjas/go-psrpcore)](https://goreportcard.com/report/github.com/smnsjas/go-psrpcore)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
<!-- markdownlint-enable MD013 -->

Pure Go implementation of the PowerShell Remoting Protocol (PSRP).

See the [protocol compliance matrix](docs/protocol.md) for specification sections, regression tests and known limits.

Build and test with Go 1.27.5. This is the only supported toolchain.

## Overview

<!-- markdownlint-disable MD013 -->
This library implements the [MS-PSRP](https://docs.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/)
protocol. Applications own the network connection or child process. The
`outofproc` adapter handles PowerShell packet framing. The pool routes
messages to individual pipelines and dispatches interactive host calls.
<!-- markdownlint-enable MD013 -->

## Features

- **Transport-agnostic** - Works over any bidirectional byte stream
- Runspace pools, pipelines and a subset of interactive host methods
- **Object serialization** - CLIXML encode/decode for PowerShell objects
- Secure strings and credentials on authenticated sessions with a negotiated key
- **Streaming output** - Progress, Debug, Verbose, Warning, Error,
  Information records
- **Availability Monitoring** - Tracks available runspaces on the server via
  `RUNSPACE_AVAILABILITY` messages
- **Dynamic Transport Swap** - `SetTransport()` allows replacing the underlying
  transport for reconnection scenarios

## Installation

```bash
go get github.com/smnsjas/go-psrpcore
```

## Quick Start

With PowerShell 7 on PATH, run `go run ./cmd/psrp-client` from this
checkout. It starts a local server, invokes Get-Date, checks the returned
DateTime and closes the child. Set `PWSH_PATH` to use a particular executable.

For an existing fragment transport, this example runs one command with a
bounded result. The caller owns the transport and supplies a context with a
deadline. Use an adapter for a raw PowerShell process or a network channel.

```go
package example

import (
    "context"
    "errors"
    "io"
    "time"

    "github.com/google/uuid"
    "github.com/smnsjas/go-psrpcore/runspace"
)

func GetDate(ctx context.Context, transport io.ReadWriter) (xml []byte, err error) {
    pool := runspace.New(transport, uuid.New())
    if err = pool.Open(ctx); err != nil {
        return nil, err
    }
    defer func() {
        cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
        defer cancel()
        err = errors.Join(err, pool.Close(cleanup))
    }()

    pl, err := pool.CreatePipelineBuilder()
    if err != nil {
        return nil, err
    }
    pl.AddCommand("Get-Date", false).SetNoInput(true)
    if err = pl.Invoke(ctx); err != nil {
        return nil, err
    }
    select {
    case <-ctx.Done():
        return nil, ctx.Err()
    case <-pl.Done():
        if err = pl.Wait(); err != nil {
            return nil, err
        }
        msg, ok := <-pl.Output()
        if !ok || len(pl.Error()) != 0 {
            return nil, errors.New("Get-Date failed to return a clean result")
        }
        return msg.Data, nil
    }
}
```

The output is raw CLIXML. For larger commands, drain all enabled streams
during execution so their buffers cannot fill. See
[the executable client](cmd/psrp-client/main.go) and
[its session helper](cmd/internal/psrpcli/session.go).

### Compatibility notes

- Read effective object properties with `PSObject.Get`. Extended members
  take precedence over adapted properties. `Members` and `Properties`
  preserve both sets independently.
- For a wire round trip, call `decoder.SetPreserveTypes(true)` before
  decoding. This keeps collection wrappers and reference identity and
  decodes versions as `serialization.VersionString`. The default returns
  native lists, string-keyed maps and version strings when possible.
- A dictionary with non-string keys decodes as `serialization.Dictionary`.
  A value with type information or extra members may be wrapped in a
  `PSObject`. Inspect `Value` before asserting the underlying type.
- Use `SetNoInput(true)` for commands with no input. A transport must
  support signaling to stop a running pipeline remotely. Pool close waits
  for acknowledgment where the transport supports a close exchange.
- Configure the [host](host/README.md) before opening the pool. See the
  [session guide](docs/session-key-implementation-guide.md) before sending
  credentials.

### Transport deadlines

Give `Pool.Open` and `Pool.Connect` a context for the handshake. The
out-of-process adapter supports cancellation while waiting for a fragment
header or body. `Pool.Connect` uses the caller's deadline and falls back to
30 seconds when the context has none. A quiet, open session can keep
waiting for data. Use `Adapter.ReadContext` to cancel a single read.

Use `adapter.SetAckTimeout(d)` to change how long acknowledged data and
control requests may take. A nonpositive value restores the five-second
default. An earlier context deadline wins. `CloseRunspace` shares one budget
across all pipeline closes and the session close. To interrupt a blocked
write, the underlying writer must support write deadlines.

### Availability queries

With the dispatch loop running, use `pool.QueryAvailableRunspaces(ctx)` to
wait for a fresh reply to a particular request. Set a deadline on `ctx`.
A successful response of zero means the pool is busy. Use
`pool.AvailableRunspaces()` for the cached value or
`pool.WaitForAvailability(ctx, n)` to wait for enough free runspaces.

### Pipeline buffering

Call `pool.SetPipelineChannelCapacity(n)` before opening a pool to change
the number of records queued per stream for new and recovered pipelines.
Zero restores 100. Explicit capacities range from 1 to 65,536. The setting
applies separately to output, errors, warnings, verbose, debug, progress
and information. Increasing it reserves more memory for every pipeline.

Drain every stream you request. A full stream can delay other commands
on the same dispatcher until a consumer reads, the pipeline is canceled
or `Pipeline.SetChannelTimeout` expires (five seconds by default).

## Use Cases

This library is designed to be composed with transport implementations:

| Transport | Use Case | Example Project |
| --------- | -------- | --------------- |
| **AF_HYPERV / VMBus** | PowerShell Direct to Hyper-V VMs | [go-psrp](https://github.com/smnsjas/go-psrp) |
| **WSMan / HTTP(S)** | Traditional WinRM remoting | [go-psrp](https://github.com/smnsjas/go-psrp) |
| **SSH** | PowerShell Core remoting | Use `golang.org/x/crypto/ssh` |
| **Named Pipes** | Local PowerShell remoting | Use OS-specific pipe APIs |

## Package Structure

```text
go-psrpcore/
├── runspace/            # RunspacePool management
├── pipeline/            # Pipeline execution
├── messages/            # PSRP message type definitions
├── fragments/           # Message fragmentation/reassembly
├── serialization/       # CLIXML serialization
├── objects/             # PowerShell complex objects
├── host/                # Host callback interface
└── outofproc/           # OutOfProcess transport adapter (for HVSocket/SSH)
```

## Architecture

### Execution model

The codecs operate on bytes. An open pool runs a dispatcher and uses an
ordered, bounded callback queue. For a blocking stream, provide a
context-aware reader or an owned, closable reader. Release the underlying
connection after shutting down the pool.

### PSRP Protocol Layers

<!-- markdownlint-disable MD013 -->
```text
┌─────────────────────────────────────────┐
│           PowerShell API                │  High-level commands
├─────────────────────────────────────────┤
│           Pipeline Layer                │  Command execution
├─────────────────────────────────────────┤
│         RunspacePool Layer              │  Session management
├─────────────────────────────────────────┤
│           Message Layer                 │  41 message types
├─────────────────────────────────────────┤
│          Fragment Layer                 │  Chunking large messages
├─────────────────────────────────────────┤
│        Serialization Layer              │  CLIXML encode/decode
└─────────────────────────────────────────┘
```
<!-- markdownlint-enable MD013 -->

## Design & Performance

We maintain detailed design documentation and performance analysis in the
`docs/` directory:

<!-- markdownlint-disable MD013 -->
- [Development Journey](docs/development-journey.md) - Lessons learned building the protocol
- [Security Implementation Guide](docs/session-key-implementation-guide.md) - SecureString and encryption implementation details
<!-- markdownlint-enable MD013 -->
- [Performance Baselines](docs/BASELINE_PERFORMANCE.md) - Benchmark results

See [docs/README.md](docs/README.md) for the full index.

## Logging

Call `pool.SetSlogLogger(logger)` before opening the pool and check its
error. `EnableDebugLogging` reads `PSRP_LOG_LEVEL`.

## Testing

### Functional tests

With PowerShell 7 installed, these tests verify actual host callbacks,
secure-value exchange and the returned command result. Set `PWSH_PATH`
explicitly in CI so a missing executable fails the Get-Date check.

```bash
PWSH_PATH=pwsh go test -count=1 -timeout=2m -v -run '^TestPowerShell' ./cmd/...
bash test/consumer.sh
```

### Unit Tests

Run the full test suite (including sub-packages):

```bash
go test ./...
```

## Related Projects

<!-- markdownlint-disable MD013 -->
- [psrpcore](https://github.com/jborean93/psrpcore) - Python PSRP implementation (reference)
- [pypsrp](https://github.com/jborean93/pypsrp) - Python PSRP client with WSMan transport
- [go-psdirect](https://github.com/jasonmfehr/go-psdirect) - PowerShell Direct for Hyper-V (uses this library)
<!-- markdownlint-enable MD013 -->

## Contributing

Contributions are welcome! We follow standard Go project guidelines.

### Reporting Bugs

Please open an issue on GitHub with:

1. A clear description of the bug
2. Minimal reproduction steps
3. Full stack trace (if applicable)
4. Environment details (OS, Go version, PowerShell version)

### Pull Requests

1. Fork the repository
2. Create a feature branch (`git checkout -b feature/amazing-feature`)
3. Commit your changes (`git commit -m 'Add amazing feature'`)
4. Push to the branch (`git push origin feature/amazing-feature`)
5. Open a Pull Request

### Coding Standards

- **Formatting**: run `go fmt ./...`
- **Linting**: We use `golangci-lint`. Ensure your code passes all linters.
- **Tests**: Add unit tests for new features. Ensure all tests pass.

### Running Tests

Run the full test suite:

```bash
go test -v ./...
```

## License

MIT License - see [LICENSE](LICENSE) for details.

## Acknowledgements

This library references the [pypsrp](https://github.com/jborean93/pypsrp) and
[psrpcore](https://github.com/jborean93/psrpcore) projects by
[Jordan Borean](https://github.com/jborean93). These implementations served as
the primary reference for the protocol logic.
