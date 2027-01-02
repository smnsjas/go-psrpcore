package runspace

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

const appOptionsKey = "options"

func TestInitializationOptions(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	defer p.cleanup(StateClosed, nil)
	for _, tc := range []struct {
		thread, apartment int32
	}{
		{0, 2}, {1, 0}, {2, 1}, {3, 2}, {-1, 17},
	} {
		if tc.thread != 0 {
			values := []string{"a", "b"}
			args := map[string]any{appOptionsKey: map[string]any{"v": values}}
			if err := p.SetInitializationOptions(tc.thread, tc.apartment, args); err != nil {
				t.Fatal(err)
			}
			values[0], args[appOptionsKey] = "changed", nil
		}
		msg, err := p.createInitRunspacePoolMessage(2, 7)
		if err != nil {
			t.Fatal(err)
		}
		obj, err := decodeMetadataObject(msg.Data)
		if err != nil {
			t.Fatal(err)
		}
		m := obj.Members
		if len(m) != 6 || m["MinRunspaces"] != int32(2) || m["MaxRunspaces"] != int32(7) || m["HostInfo"] == nil {
			t.Fatalf("invalid INIT_RUNSPACEPOOL: %s", msg.Data)
		}
		checkInitEnums(t, m, tc.thread, tc.apartment)
		checkApplicationArguments(t, m["ApplicationArguments"], tc.thread == 0)
	}
	p.ResumeOpened()
	if err := p.SetInitializationOptions(0, 2, nil); !errors.Is(err, ErrInvalidState) {
		t.Fatal("changed options after opening")
	}
}

func TestPrimitiveDictionaryRestrictions(t *testing.T) {
	loop := map[string]any{}
	loop["self"] = loop
	if _, err := serialization.NewPrimitiveDictionary(loop); !errors.Is(err, serialization.ErrMaxRecursionDepth) {
		t.Fatalf("cyclic dictionary: %v", err)
	}
	for _, invalid := range []any{
		objects.ScriptBlock{}, &objects.SecureString{}, []any{objects.ScriptBlock{}},
		map[int]string{}, []any{map[string]any{}}, []any{[]int{1}}, &serialization.PSObject{},
	} {
		nested := map[string]any{"child": map[string]any{"value": invalid}}
		if _, err := serialization.NewPrimitiveDictionary(nested); !errors.Is(err, serialization.ErrUnsupportedType) {
			t.Errorf("accepted %T as a primitive", invalid)
		}
	}
}

func TestUserEventFields(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	defer p.cleanup(StateClosed, nil)
	p.ResumeOpened()
	events := p.UserEvents()
	const wire = `<Obj RefId="0"><MS><I32 N="PSEventArgs.EventIdentifier">7</I32>` +
		`<S N="PSEventArgs.SourceIdentifier">source</S><DT N="PSEventArgs.TimeGenerated">2026-01-02T03:04:05Z</DT>` +
		`<S N="PSEventArgs.Sender">sender</S><Obj N="PSEventArgs.SourceArgs" RefId="1"><LST><B>true</B></LST></Obj>` +
		`<S N="PSEventArgs.MessageData">item</S><Nil N="PSEventArgs.ComputerName"/>` +
		`<G N="PSEventArgs.RunspaceId">00000000-0000-0000-0000-000000000001</G></MS></Obj>`
	msg := &messages.Message{Type: messages.MessageTypeUserEvent, Destination: messages.DestinationClient, RunspaceID: p.ID(), Data: []byte(wire)}
	if stop, err := p.dispatchPoolMessage(t.Context(), msg); stop || err != nil || len(events) != 1 {
		t.Fatalf("dispatch USER_EVENT: %v", err)
	}
	obj, err := decodeMetadataObject((<-events).Data)
	if err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]any{
		"EventIdentifier": int32(7), "SourceIdentifier": "source", "TimeGenerated": time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		"Sender": "sender", "SourceArgs": []any{true}, "MessageData": "item", "ComputerName": nil, "RunspaceId": uuid.UUID{15: 1},
	} {
		if got, ok := obj.Get("PSEventArgs." + field); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", field, got, want)
		}
	}
}

func checkApplicationArguments(t *testing.T, args any, wantNull bool) {
	t.Helper()
	if wantNull {
		if args != nil {
			t.Fatal("expected null application arguments by default")
		}
		return
	}
	for _, name := range []string{appOptionsKey, "v"} {
		dict := args.(*serialization.PSObject)
		items := dict.Value.(serialization.Dictionary)
		if dict.TypeNames[0] != "System.Management.Automation.PSPrimitiveDictionary" || len(items) != 1 || items[0].Key != name {
			t.Fatalf("invalid dictionary %s", name)
		}
		args = items[0].Value
	}
	if !reflect.DeepEqual(args, []any{"a", "b"}) {
		t.Fatal("application arguments changed after setup")
	}
}

func checkInitEnums(t *testing.T, m map[string]any, thread, apartment int32) {
	t.Helper()
	for key, want := range map[string]int32{"PSThreadOptions": thread, "ApartmentState": apartment} {
		enum, ok := m[key].(*serialization.PSObject)
		if !ok || enum.Value != want || len(enum.TypeNames) != 4 || enum.TypeNames[1] != "System.Enum" {
			t.Errorf("%s did not carry signed value %d", key, want)
		}
	}
}
