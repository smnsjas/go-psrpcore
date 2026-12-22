# Serialization and message performance baseline

Measured on December 22, 2026 with Go 1.27.5 on macOS 27.3, darwin/arm64,
Apple M1 Pro, GOMAXPROCS 10. The table reports the median of five samples per
benchmark with a 300 ms minimum per sample.

| Benchmark | Fixture | Time/op | Bytes/op | Allocs/op |
| --- | --- | ---: | ---: | ---: |
| SerializePSObject | Three properties, two type names and a display string | 765.7 ns | 339 | 4 |
| SerializeSmallObject | One property, copied output | 435.1 ns | 208 | 2 |
| SerializeUnsafeSmallObject | One property, borrowed output | 394.8 ns | 16 | 1 |
| SerializeWithReferences | Three properties pointing to one nested object | 928.1 ns | 352 | 3 |
| RoundTripSmall | One property through a PSRP message and a single fragment | 4.219 µs | 7,482 | 65 |
| RoundTripMedium | Twenty properties through a PSRP message and multiple fragments | 21.276 µs | 23,388 | 289 |

Each serialization iteration starts with fresh document references. The
reference benchmark shares the nested object within each document and checks
that all three decoded properties point to it. The round-trip benchmarks encode
and decode the fragment bytes, reassemble the message, and decode its CLIXML
payload. They run in memory with fragment ceilings of 4,096 bytes for the small
fixture and 512 bytes for the medium fixture. Output comparisons run outside
the timed loops.

Run from the repository root.

```bash
GOWORK=off GOTOOLCHAIN=go1.27.5 go test ./serialization ./test -run '^$' \
  -bench '^(BenchmarkSerializePSObject|BenchmarkSerializeSmallObject|BenchmarkSerializeUnsafeSmallObject|BenchmarkSerializeWithReferences|BenchmarkRoundTripSmall|BenchmarkRoundTripMedium)$' \
  -benchmem -benchtime=300ms -count=5
```
