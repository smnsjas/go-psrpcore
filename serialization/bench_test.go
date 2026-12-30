package serialization

import (
	"bytes"
	"fmt"
	"reflect"
	"strconv"
	"testing"
)

func BenchmarkSerializeGenericMap(b *testing.B) {
	for _, size := range []int{8, 128, 1024} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			m := make(map[any]any, size)
			want := make(Dictionary, 0, size)
			for i := range size {
				key := fmt.Sprintf("key%04d", i)
				m[key] = i
				want = append(want, DictionaryEntry{key, i})
			}
			s := NewSerializer()
			defer s.Close()
			expected, err := s.SerializeRaw(want)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			var data []byte
			for b.Loop() {
				data, err = s.SerializeRaw(m)
				if err != nil {
					b.Fatal(err)
				}
			}
			if !bytes.Equal(data, expected) {
				b.Fatal("generic map encoding changed")
			}
		})
	}
}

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
