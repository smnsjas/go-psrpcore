package host

import (
	"errors"
	"reflect"
	"testing"

	"github.com/smnsjas/go-psrpcore/serialization"
)

func roundTripParameters(t *testing.T, args ...any) []any {
	t.Helper()
	data, err := EncodeRemoteHostCall(&RemoteHostCall{CallID: 1, MethodID: MethodIDPrompt, MethodParameters: args})
	if err != nil {
		t.Fatal(err)
	}
	call, err := DecodeRemoteHostCall(data)
	if err != nil || len(call.MethodParameters) != len(args) {
		t.Fatalf("decoded parameters: %v", err)
	}
	return call.MethodParameters
}

func TestHostParameterCollections(t *testing.T) {
	const decline = "&No"
	const choiceType = "System.Management.Automation.Host.ChoiceDescription"
	const label = "&選択"
	choices := []TypedValue{
		{TypeName: choiceType, Value: Object{labelProperty: label, helpProperty: nil}},
		{TypeName: choiceType, Value: Object{labelProperty: decline}},
	}
	params := roundTripParameters(t, "タイトル", int32(7), choices)
	if params[0] != "タイトル" || params[1] != int32(7) {
		t.Fatal("host parameters reordered")
	}
	items := params[2].([]any)
	for _, item := range items {
		obj := item.(*serialization.PSObject)
		fields := obj.Members["V"].(*serialization.PSObject)
		if obj.Members["T"] != choiceType || len(fields.Members) != 1 || len(fields.Properties) != 0 {
			t.Fatal("expected typed envelope with a single non-null extended field")
		}
	}
	got, err := convertToChoiceDescriptions(items)
	if err != nil || len(got) != 2 || got[0].Label != label || got[1].Label != decline {
		t.Fatalf("choices: %+v, %v", got, err)
	}
}

func TestHostParameterDictionary(t *testing.T) {
	const arrayType = "System.Int32[,,]"
	const intType = "System.Int32"
	dict := serialization.Dictionary{{
		Key: TypedValue{TypeName: intType, Value: int32(5)},
		Value: map[string]TypedValue{"values": {TypeName: arrayType, Value: Array{
			Dimensions: []int32{1, 2, 2}, Elements: []any{int32(1), int32(2), int32(3), int32(4)},
		}}},
	}}
	got := roundTripParameters(t, dict)[0].(serialization.Dictionary)
	key := got[0].Key.(*serialization.PSObject).Members
	entry := got[0].Value.(map[string]any)["values"].(*serialization.PSObject).Members
	if key["T"] != intType || key["V"] != int32(5) || entry["T"] != arrayType {
		t.Fatal("dictionary lost its key or its typed value")
	}
	array := entry["V"].(*serialization.PSObject)
	if !reflect.DeepEqual(array.Members[lengths], []any{int32(1), int32(2), int32(2)}) ||
		!reflect.DeepEqual(array.Members[elements], []any{int32(1), int32(2), int32(3), int32(4)}) {
		t.Fatal("array dimensions or element order changed")
	}
}

func TestInvalidHostParameters(t *testing.T) {
	for _, invalid := range []any{
		TypedValue{}, Array{}, Array{Dimensions: []int32{-1}},
		Array{Dimensions: []int32{1, 2}, Elements: []any{1}},
		Array{Dimensions: []int32{1 << 30, 1 << 30, 16}, Elements: []any{1}},
	} {
		if _, err := encodeParameter(invalid, 0); !errors.Is(err, errArguments) {
			t.Errorf("invalid %T: %v", invalid, err)
		}
	}
	if _, err := encodeParameter(Array{Dimensions: []int32{2, 0, 3}}, 0); err != nil {
		t.Fatalf("empty array: %v", err)
	}
	cycle := Object{}
	cycle["self"] = cycle
	if _, err := encodeParameter(cycle, 0); !errors.Is(err, serialization.ErrMaxRecursionDepth) {
		t.Fatal("recursive host object was not bounded")
	}
}
