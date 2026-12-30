// Package serialization encodes and decodes PowerShell objects in CLIXML.
//
// [Serializer.Serialize] writes a CLIXML document with an Objs root.
// [Serializer.SerializeRaw] writes a single PSRP value without that wrapper.
// [Serializer.SerializeMultipleRaw] writes a sequence with shared references.
// [Deserializer.Deserialize] accepts either form. Each call starts a fresh
// set of object and type-name references.
//
// # Preserving wire types
//
// By default, the decoder returns strings for versions and Go collections
// for plain lists and hashtables. Use [Deserializer.SetPreserveTypes] to
// retain [VersionString] values and collection wrappers. Reuse the same
// [PSObject] or [TypedList] pointer to encode shared references. Ordinary
// Go maps and slices are encoded by value.
//
// [TimeSpan] uses 100-nanosecond ticks. As in PowerShell, whole years
// become 365 days each and remaining months become 30 days each.
// For enums with an underlying type other than int32, use [PSObject]
// with the enum type names, display text and a Value of the appropriate
// integer type. Information records use [PSObject] for remoting properties.
//
// See [2.2.5] of MS-PSRP for the serialization rules.
//
// [2.2.5]: https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/b2baf403-78aa-4f41-b140-cc4f5090cd68
package serialization
