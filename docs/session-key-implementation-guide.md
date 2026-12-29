# Secure values in PSRP

Use an authenticated, integrity-protected connection to a trusted peer.
PSRP's legacy secure-string format depends on the surrounding transport.
It provides no server identity check.

## Client sequence

1. Open the pool with a dispatcher that receives pool-level messages.
2. Before building a pipeline with secure parameters, call
   `pool.ExchangeSessionKey(ctx)` with a deadline. Concurrent callers share
   the exchange. A caller can stop waiting without canceling other callers.
3. Create a value with `objects.NewSecureString` and check the error.
   Use `defer value.Clear()`. Supply it directly or use
   `objects.NewPSCredential(user, value)`.
4. To read a secure result, use
   `serialization.NewDeserializerWithEncryption(pool.EncryptionProvider())`.
   Close the deserializer and clear returned secure values. If plaintext is
   needed, check `Decrypt` and clear the returned byte slice after use.
5. Close the pool. Retained session providers become unusable.

A session without an active dispatcher cannot start the exchange. The
standard host handler can request a key during an interactive prompt once
the dispatcher is running. A transport that handles replies outside the
pool needs its own negotiated provider and routing. Missing session keys
cause serialization to fail with `serialization.ErrNoSessionKey`.

## Storage and transport

The Go object stores an encrypted local copy with its own key. The provider
boundary takes and returns UTF-8 plaintext bytes. The pool provider handles
the [PSRP SecureString format](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/69b9dc01-a843-4f91-89f8-0205f021a7dd).
The local encrypted buffer is unsuitable as wire data. The authenticated
PSRP 2.3 exchange uses the standard Go RSA session-key API and AES-256-CBC
as required by the peer. This compatibility code is confined to the pool.
Use a new pool for a new security context.

Clearing mutable buffers reduces their lifetime. Go strings and copies made
by the runtime can remain in memory. Avoid secrets in logs, error messages,
command-line arguments and fixtures.

## Interoperability

Run `go test -count=1 -v -run '^TestPowerShell' ./cmd/...` with PowerShell 7
installed. The tests launch a local child process, exchange synthetic values
in both directions and exercise concurrent key requests. They require no
remote credentials.
