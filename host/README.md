# PowerShell host callbacks

Install a `host.Host` with `pool.SetHost` before opening the runspace.
The pool advertises the available host and UI. A pipeline can inherit that
host. The client runs callbacks in order on a bounded per-pool queue, so
long-running callbacks should honor cancellation. For noninteractive
commands, use `host.NewNullHost()` and avoid scripts that prompt.

## Implementing a prompt

Embed the default host and override the UI methods your application supports.
This example takes a prepared line of input. A real UI should avoid placing
passwords in ordinary strings or logging prompt data.

```go
type localHost struct {
    *host.NullHost
    input string
}

func (h localHost) UI() host.HostUI {
    return &lineUI{input: h.input}
}

type lineUI struct {
    host.NullHostUI
    input string
}

func (ui *lineUI) ReadLine() (string, error) { return ui.input, nil }
```

For a cancellation-aware host, implement
`HandleHostCall(context.Context, *host.RemoteHostCall) *host.RemoteHostResponse`.
The method must return promptly when canceled. The pool supplies the request
identifiers. Avoid returning raw diagnostic information to the peer.

## Wire contract

The [method IDs](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/ddd2a4d1-797d-4d73-8372-7a77a62fb204)
are defined in [callback.go](callback.go). Common UI calls include

| ID | Method |
| --- | --- |
| 11 | ReadLine |
| 12 | ReadLineAsSecureString |
| 13–17 | Write and WriteLine overloads |
| 18–22 | Error, debug, progress, verbose and warning output |
| 23 | Prompt |
| 24–25 | PromptForCredential |
| 26 | PromptForChoice |

A call contains `ci` (Int64), `mi` (method enum) and `mp` (list).
A reply echoes `ci` and `mi` and carries `mr` for the result or `me` for a
sanitized exception record. A call with ID `-100` needs no reply.
Each message is one raw CLIXML object.

[Secure prompts](../docs/session-key-implementation-guide.md) require
a session key. The default handler returns an exception for multiple selection.
Full raw-console and interactive-session hosting are outside the implemented subset. See [the local peer tests](../cmd/internal/psrpcli/host_interop_test.go)
for ordinary input, exceptions, credentials and secure values.

Run `go test ./host` for the codec and handler tests and
`go test -count=1 -v ./cmd/internal/psrpcli -run TestPowerShellHostInterop`
with a local PowerShell 7 executable.
