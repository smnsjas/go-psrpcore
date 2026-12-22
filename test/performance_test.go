package psrp_test

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/outofproc"
	"github.com/smnsjas/go-psrpcore/serialization"
)

const (
	stringTypeName       = "System.String"
	customObjectTypeName = "System.Management.Automation.PSCustomObject"
	valueProperty        = "Value"
	benchmarkString      = "test"
)

// Baseline Benchmark Suite
// Run with: go test -bench=. -benchmem -count=5 -run=^$ > baseline.txt
// Compare: benchstat baseline.txt optimized.txt

// =============================================================================
// Serialization Benchmarks
// =============================================================================

func BenchmarkSerializeSmallObject(b *testing.B) {
	ser := serialization.NewSerializer()
	defer ser.Close()
	benchmarkSerializeSmallObject(b, ser.Serialize)
}

func BenchmarkSerializeUnsafeSmallObject(b *testing.B) {
	ser := serialization.NewSerializer()
	defer ser.Close()
	benchmarkSerializeSmallObject(b, ser.SerializeUnsafe)
}

func benchmarkSerializeSmallObject(b *testing.B, serialize func(any) ([]byte, error)) {
	obj := &serialization.PSObject{
		TypeNames:  []string{stringTypeName},
		Properties: map[string]any{valueProperty: benchmarkString},
	}

	b.ReportAllocs()
	var data []byte
	for b.Loop() {
		var err error
		data, err = serialize(obj)
		if err != nil {
			b.Fatal(err)
		}
	}
	d := serialization.NewDeserializer()
	defer d.Close()
	values, err := d.Deserialize(data)
	if err != nil {
		b.Fatal(err)
	}
	if len(values) != 1 || !reflect.DeepEqual(values[0], obj) {
		b.Fatalf("unexpected serialized object: %#v", values)
	}
}

func BenchmarkSerializeMediumObject(b *testing.B) {
	obj := &serialization.PSObject{
		TypeNames:  []string{customObjectTypeName},
		Properties: make(map[string]interface{}),
	}
	for i := 0; i < 10; i++ {
		obj.Properties[fmt.Sprintf("Property%d", i)] = fmt.Sprintf("Value%d", i)
	}

	ser := serialization.NewSerializer()
	defer ser.Close()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ser.Serialize(obj)
		if err != nil {
			b.Fatal(err)
		}
		ser.Reset()
	}
}

func BenchmarkSerializeLargeObject(b *testing.B) {
	obj := &serialization.PSObject{
		TypeNames:  []string{customObjectTypeName},
		Properties: make(map[string]interface{}),
	}
	for i := 0; i < 50; i++ {
		obj.Properties[fmt.Sprintf("Property%d", i)] = fmt.Sprintf("Value%d", i)
	}

	ser := serialization.NewSerializer()
	defer ser.Close()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ser.Serialize(obj)
		if err != nil {
			b.Fatal(err)
		}
		ser.Reset()
	}
}

func BenchmarkSerializeWithReferences(b *testing.B) {
	// Create object graph with references
	inner := &serialization.PSObject{
		TypeNames:  []string{"InnerObject"},
		Properties: map[string]interface{}{"Inner": "value"},
	}
	outer := &serialization.PSObject{
		TypeNames: []string{"OuterObject"},
		Properties: map[string]interface{}{
			"Ref1": inner,
			"Ref2": inner, // Same reference
			"Ref3": inner,
		},
	}

	ser := serialization.NewSerializer()
	defer ser.Close()

	b.ReportAllocs()
	var data []byte
	for b.Loop() {
		var err error
		data, err = ser.Serialize(outer)
		if err != nil {
			b.Fatal(err)
		}
	}
	d := serialization.NewDeserializer()
	defer d.Close()
	values, err := d.Deserialize(data)
	if err != nil || len(values) != 1 {
		b.Fatalf("decode shared object: %v (%d results)", err, len(values))
	}
	result, ok := values[0].(*serialization.PSObject)
	if !ok {
		b.Fatalf("expected object, got %T", values[0])
	}
	shared, found := result.Properties["Ref1"].(*serialization.PSObject)
	if !found || result.Properties["Ref2"] != shared || result.Properties["Ref3"] != shared {
		b.Fatal("serialized document did not share its inner object")
	}
}

func BenchmarkSerializeString(b *testing.B) {
	ser := serialization.NewSerializer()
	defer ser.Close()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ser.SerializeRaw("test string value")
		if err != nil {
			b.Fatal(err)
		}
		ser.Reset()
	}
}

func BenchmarkSerializeInt32(b *testing.B) {
	ser := serialization.NewSerializer()
	defer ser.Close()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ser.SerializeRaw(int32(12345))
		if err != nil {
			b.Fatal(err)
		}
		ser.Reset()
	}
}

func BenchmarkSerializeHashtable(b *testing.B) {
	hashtable := map[string]interface{}{
		"Key1": "Value1",
		"Key2": int32(123),
		"Key3": true,
		"Key4": []byte("data"),
	}

	ser := serialization.NewSerializer()
	defer ser.Close()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ser.SerializeRaw(hashtable)
		if err != nil {
			b.Fatal(err)
		}
		ser.Reset()
	}
}

func BenchmarkDeserializeSmallObject(b *testing.B) {
	obj := &serialization.PSObject{
		TypeNames: []string{stringTypeName},
		Properties: map[string]interface{}{
			valueProperty: benchmarkString,
		},
	}
	ser := serialization.NewSerializer()
	data, err := ser.Serialize(obj)
	ser.Close()
	if err != nil {
		b.Fatal(err)
	}

	deser := serialization.NewDeserializer()
	defer deser.Close()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := deser.Deserialize(data)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// =============================================================================
// Fragment Benchmarks
// =============================================================================

func BenchmarkFragmentEncode(b *testing.B) {
	frag := &fragments.Fragment{
		ObjectID:   1,
		FragmentID: 0,
		Start:      true,
		End:        true,
		Data:       make([]byte, 1024),
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := frag.Encode()
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFragmentDecode(b *testing.B) {
	frag := &fragments.Fragment{
		ObjectID:   1,
		FragmentID: 0,
		Start:      true,
		End:        true,
		Data:       make([]byte, 1024),
	}
	encoded, err := frag.Encode()
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		f, err := fragments.Decode(encoded)
		if err != nil {
			b.Fatal(err)
		}
		f.Release()
	}
}

func BenchmarkFragmentEncodeLarge(b *testing.B) {
	frag := &fragments.Fragment{
		ObjectID:   1,
		FragmentID: 0,
		Start:      true,
		End:        true,
		Data:       make([]byte, 32768), // 32KB
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := frag.Encode()
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFragmentAssemble(b *testing.B) {
	// Create multiple fragments
	fragmenter := fragments.NewFragmenter(1024)
	data := make([]byte, 4096) // 4KB data = 4 fragments
	frags, err := fragmenter.Fragment(data)
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		assembler := fragments.NewAssembler()
		for _, frag := range frags {
			complete, _, err := assembler.Add(frag)
			if err != nil {
				b.Fatal(err)
			}
			if complete && frag != frags[len(frags)-1] {
				b.Fatal("completed too early")
			}
		}
	}
}

// =============================================================================
// Message Benchmarks
// =============================================================================

func BenchmarkMessageEncode(b *testing.B) {
	msg := &messages.Message{
		Destination: messages.DestinationServer,
		Type:        messages.MessageTypeCreatePipeline,
		RunspaceID:  uuid.New(),
		PipelineID:  uuid.New(),
		Data:        make([]byte, 1024),
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := msg.Encode()
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMessageDecode(b *testing.B) {
	msg := &messages.Message{
		Destination: messages.DestinationServer,
		Type:        messages.MessageTypeCreatePipeline,
		RunspaceID:  uuid.New(),
		PipelineID:  uuid.New(),
		Data:        make([]byte, 1024),
	}
	encoded, err := msg.Encode()
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := messages.Decode(encoded)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// =============================================================================
// Transport Benchmarks
// =============================================================================

func BenchmarkTransportSendData(b *testing.B) {
	var buf bytes.Buffer
	transport := outofproc.NewTransport(&buf, &buf)
	data := make([]byte, 4096)
	guid := uuid.New()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		err := transport.SendData(guid, data)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransportSendDataSmall(b *testing.B) {
	var buf bytes.Buffer
	transport := outofproc.NewTransport(&buf, &buf)
	data := make([]byte, 256)
	guid := uuid.New()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		err := transport.SendData(guid, data)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransportSendCommand(b *testing.B) {
	var buf bytes.Buffer
	transport := outofproc.NewTransport(&buf, &buf)
	guid := uuid.New()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		err := transport.SendCommand(guid)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransportReceivePacket(b *testing.B) {
	// Pre-generate packet lines
	lines := make([]string, b.N)
	for i := 0; i < b.N; i++ {
		lines[i] = "<Data Stream='Default' PSGuid='00000000-0000-0000-0000-000000000000'>dGVzdGRhdGE=</Data>\n"
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf := bytes.NewBufferString(lines[i])
		transport := outofproc.NewTransport(buf, io.Discard)
		_, err := transport.ReceivePacket()
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransportReceiveCommand(b *testing.B) {
	lines := make([]string, b.N)
	for i := 0; i < b.N; i++ {
		lines[i] = "<Command PSGuid='12345678-1234-1234-1234-123456789012' />\n"
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf := bytes.NewBufferString(lines[i])
		transport := outofproc.NewTransport(buf, io.Discard)
		_, err := transport.ReceivePacket()
		if err != nil {
			b.Fatal(err)
		}
	}
}

// =============================================================================
// End-to-End Benchmarks
// =============================================================================

func BenchmarkRoundTripSmall(b *testing.B) {
	obj := &serialization.PSObject{
		TypeNames:  []string{stringTypeName},
		Properties: map[string]any{valueProperty: benchmarkString},
	}
	benchmarkMessageRoundTrip(b, obj, 4096)
}

func BenchmarkRoundTripMedium(b *testing.B) {
	// Medium object with multiple properties
	obj := &serialization.PSObject{
		TypeNames:  []string{customObjectTypeName},
		Properties: make(map[string]interface{}),
	}
	for i := 0; i < 20; i++ {
		obj.Properties[fmt.Sprintf("Prop%d", i)] = fmt.Sprintf("Value%d", i)
	}

	// A 512-byte fragment limit makes this a multi-fragment message.
	benchmarkMessageRoundTrip(b, obj, 512)
}

func benchmarkMessageRoundTrip(b *testing.B, obj *serialization.PSObject, fragmentSize int) {
	runspaceID, pipelineID := uuid.New(), uuid.New()
	b.ReportAllocs()
	var out []any
	for b.Loop() {
		ser := serialization.NewSerializer()
		payload, err := ser.SerializeRaw(obj)
		ser.Close()
		if err != nil {
			b.Fatal(err)
		}
		msg := messages.NewCreatePipeline(runspaceID, pipelineID, payload)
		frame, err := msg.Encode()
		if err != nil {
			b.Fatal(err)
		}
		chunks, err := fragments.NewFragmenter(fragmentSize).Fragment(frame)
		if err != nil {
			b.Fatal(err)
		}

		assembler := fragments.NewAssembler()
		var assembled []byte
		for _, frag := range chunks {
			encoded, encodeErr := frag.Encode()
			if encodeErr != nil {
				b.Fatal(encodeErr)
			}
			wireFragment, decodeErr := fragments.Decode(encoded)
			if decodeErr != nil {
				b.Fatal(decodeErr)
			}
			complete, data, addErr := assembler.Add(wireFragment)
			if addErr != nil {
				b.Fatal(addErr)
			}
			if complete {
				assembled = data
			}
		}
		received, err := messages.Decode(assembled)
		if err != nil {
			b.Fatal(err)
		}
		d := serialization.NewDeserializer()
		out, err = d.Deserialize(received.Data)
		d.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
	if len(out) != 1 || !reflect.DeepEqual(out[0], obj) {
		b.Fatalf("unexpected round-trip output: %#v", out)
	}
}

func BenchmarkTransportRoundTrip(b *testing.B) {
	// Test outofproc send -> receive cycle
	guid := uuid.New()
	data := make([]byte, 1024)

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var buf bytes.Buffer
		transport := outofproc.NewTransport(&buf, &buf)

		// Send
		err := transport.SendData(guid, data)
		if err != nil {
			b.Fatal(err)
		}

		// Receive
		_, err = transport.ReceivePacket()
		if err != nil {
			b.Fatal(err)
		}
	}
}
