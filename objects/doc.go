// Package objects defines PowerShell values used by the PSRP serializer.
//
// Use [NewPowerShell] to build a pipeline and [NewPSCredential] to associate
// a user name with a [SecureString]. Secure values require a negotiated
// session key for transmission.
//
// [ErrorRecord], [DebugRecord], [WarningRecord], [VerboseRecord],
// [InformationRecord] and [ProgressRecord] describe PowerShell streams.
//
// See [MS-PSRP] for the wire representations.
//
// [MS-PSRP]: https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/
package objects
