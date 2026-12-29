// Package psrp identifies the go-psrpcore module.
//
// Use runspace.New with a transport that carries PSRP fragments. The outofproc
// package adapts a PowerShell process's packet streams to that interface.
// The caller owns the process or remote connection. Open the pool with a
// bounded context, then use Pool.CreatePipelineBuilder, AddCommand and Invoke.
// Consume streams while the pipeline runs, check Wait and close the pool
// before closing the transport. See cmd/psrp-client for a complete example.
//
// The messages and fragments packages implement wire framing. The serialization
// package reads and writes CLIXML. The objects and host packages model typed
// values and interactive callbacks.
//
// Protocol specification: https://learn.microsoft.com/openspecs/windows_protocols/ms-psrp/
package psrp

// Version is the library version.
const Version = "0.1.0-dev"
