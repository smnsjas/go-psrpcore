package serialization

import (
	"reflect"
	"testing"
)

func benchmarkObject() *PSObject {
	return &PSObject{
		TypeNames: []string{"System.String", typeNameObject},
		Properties: map[string]any{
			"foo": "bar",
			"baz": int32(123),
			"qux": true,
		},
		ToString: "test object",
	}
}

func BenchmarkSerializePSObject(b *testing.B) {
	obj := benchmarkObject()
	ser := NewSerializer()
	defer ser.Close()
	b.ReportAllocs()
	var data []byte
	for b.Loop() {
		var err error
		data, err = ser.Serialize(obj)
		if err != nil {
			b.Fatal(err)
		}
	}
	d := NewDeserializer()
	defer d.Close()
	values, err := d.Deserialize(data)
	if err != nil {
		b.Fatal(err)
	}
	if len(values) != 1 || !reflect.DeepEqual(values[0], obj) {
		b.Fatalf("unexpected serialized object: %#v", values)
	}
}

func BenchmarkDeserializePSObject(b *testing.B) {
	obj := benchmarkObject()
	ser := NewSerializer()
	data, err := ser.Serialize(obj)
	ser.Close()
	if err != nil {
		b.Fatal(err)
	}

	d := NewDeserializer()
	defer d.Close()
	b.ReportAllocs()
	for b.Loop() {
		if _, decodeErr := d.Deserialize(data); decodeErr != nil {
			b.Fatal(decodeErr)
		}
	}
}
