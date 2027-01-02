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

Identify the remote endpoint using trusted connection information before
requesting input. The server controls the caption and message. Implement
`host.PromptGuard` on the host to display a local warning or refuse an
interaction before the default handler reads input. Returning an error
prevents the read and sends a generic failure when the call requires a reply.
Custom `HandleHostCall` implementations must apply their own prompt policy.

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
| 1–5 | Host identity and culture |
| 6–10 | Exit request, nested prompts and application notifications |
| 11 | ReadLine |
| 12 | ReadLineAsSecureString |
| 13–17 | Write and WriteLine overloads |
| 18–22 | Error, debug, progress, verbose and warning output |
| 23 | Prompt |
| 24–25 | PromptForCredential |
| 26 | PromptForChoice |
| 27–44 | Console properties |
| 45–47 | Keyboard input |
| 48–51 | Screen buffer operations |
| 52–55 | Interactive session |
| 56 | Multiple selection |

A call contains `ci` (Int64), `mi` (method enum) and `mp` (list).
A reply echoes `ci` and `mi` and carries `mr` for the result or `me` for a
sanitized exception record. A call with ID `-100` needs no reply.
Each message is one raw CLIXML object.

For host-specific parameters use `[]host.TypedValue` for lists and
collections and `map[string]host.TypedValue` for object dictionaries.
Each element carries its .NET type name and value. Use
`serialization.Dictionary` for other key types, `host.Array` for flattened
multidimensional arrays and `host.Object` for non-null extended properties.
An ordinary CLIXML list retains its original element representation.

[Secure prompts](../docs/session-key-implementation-guide.md) require
a session key. See [the local peer tests](../cmd/internal/psrpcli/host_interop_test.go)
for ordinary input, multiple selection, exceptions, credentials and secure values.

## Optional capabilities

Implement `NestedPrompt`, `ApplicationObserver`, `ExitHandler` or
`InteractiveSession` on the host to manage those application actions.
The application owns the runspace stack and decides how to handle an
exit request. The library never exits the process.

Implement `ColorWriter` or `MultipleChoice` on the UI to preserve colors or
handle a list of choices. The default UI writes plain text and declines
multiple selection. Unsupported requests that expect a reply receive a
sanitized error. One-way calls never receive a reply.

To advertise a console, implement `RawUI.Console` on the UI. Its
[`objects.Console` snapshot](../objects/hostinfo.go) supplies all ten
[HostInfo defaults](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/510fd8f3-e3ac-45b4-b622-0ad5508a5ac6)
when the pool opens. Pipelines inherit the pool host. Add `ConsoleWriter`,
`Keyboard` and `ScreenBuffer` independently. Respect cancellation in
`ReadKey`. Only expose input and screen contents intended for that remote
session. Validate requested regions against the application's buffer limits
before allocating or reading cells.

Run `go test ./host` for the codec and handler tests and
`go test -count=1 -v ./cmd/internal/psrpcli -run TestPowerShellHostInterop`
with a local PowerShell 7 executable.
