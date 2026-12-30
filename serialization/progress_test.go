package serialization

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/smnsjas/go-psrpcore/objects"
)

// The fixtures are raw Write-Progress messages captured from PowerShell 7.6.9,
// with the UTF-8 BOM and the space before "/>" removed.
func TestProgressRecordWire(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()

	record := objects.ProgressRecord{
		ActivityID:        7,
		ParentActivityID:  2,
		Activity:          "Copy & verify",
		StatusDescription: "Step <1>",
		CurrentOperation:  "file _x0041_",
		PercentComplete:   54,
		SecondsRemaining:  9,
		RecordType:        objects.ProgressRecordTypeProcessing,
	}
	check := func(input any, fixture string) {
		t.Helper()
		got, err := s.SerializeRaw(input)
		if err != nil {
			t.Fatal(err)
		}
		want := bytes.TrimSpace(readPowerShellFixture(t, fixture))
		if !bytes.Equal(got, want) {
			t.Errorf("%s:\n got %s\nwant %s", fixture, got, want)
		}
	}
	const processing = "pwsh-progress-processing.xml"
	check(record, processing)
	check(ProgressRecordToPSObject(&record), processing)

	record.RecordType = objects.ProgressRecordTypeCompleted
	record.StatusDescription = "Done"
	record.CurrentOperation = ""
	record.PercentComplete = -1
	record.SecondsRemaining = -1
	const completed = "pwsh-progress-completed.xml"
	check(&record, completed)
	check(ProgressRecordToPSObject(&record), completed)
}

func TestProgressRecordRoundTrip(t *testing.T) {
	t.Parallel()
	record := &objects.ProgressRecord{
		ActivityID:        10,
		ParentActivityID:  5,
		Activity:          "Deploying application",
		StatusDescription: "Step 2/5",
		CurrentOperation:  "Uploading files",
		PercentComplete:   40,
		SecondsRemaining:  180,
		RecordType:        objects.ProgressRecordTypeProcessing,
	}
	s := NewSerializer()
	defer s.Close()
	data, err := s.Serialize(record)
	if err != nil {
		t.Fatal(err)
	}
	d := NewDeserializer()
	defer d.Close()
	values := decodeFixture(t, d, data)
	if len(values) != 1 {
		t.Fatalf("got %d records, want 1", len(values))
	}
	obj, ok := values[0].(*PSObject)
	if !ok {
		t.Fatalf("got %T, want *PSObject", values[0])
	}
	kind, ok := obj.Members["Type"].(*PSObject)
	if !ok || kind.Value != int32(0) || kind.ToString != "Processing" {
		t.Fatalf("unexpected progress type: %#v", obj.Members["Type"])
	}
	want := map[string]any{
		"ActivityId":        int32(10),
		"ParentActivityId":  int32(5),
		"Activity":          record.Activity,
		"StatusDescription": record.StatusDescription,
		"CurrentOperation":  record.CurrentOperation,
		"PercentComplete":   int32(40),
		"SecondsRemaining":  int32(180),
		"Type":              kind,
	}
	if !reflect.DeepEqual(obj.Members, want) {
		t.Errorf("members = %#v, want %#v", obj.Members, want)
	}
}

func TestProgressRecordToPSObject(t *testing.T) {
	t.Parallel()
	record := &objects.ProgressRecord{
		ActivityID: 8, Activity: "Empty", StatusDescription: "OK",
		ParentActivityID: -1, PercentComplete: -1, SecondsRemaining: -1,
	}
	obj := ProgressRecordToPSObject(record)
	if got, ok := obj.Members[progressCurrentOperation]; !ok || got != nil {
		t.Fatalf("unset operation = %#v, present = %t, want Nil", got, ok)
	}
	// Write-Progress -CurrentOperation '' distinguishes an empty string from Nil.
	obj.Members[progressCurrentOperation] = ""
	s := NewSerializer()
	defer s.Close()
	data, err := s.SerializeRaw(obj)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`<S N="CurrentOperation"></S>`)) {
		t.Errorf("explicit empty operation: %s", data)
	}
}

func TestInvalidProgressRecordType(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	for _, kind := range []objects.ProgressRecordType{-1, 2} {
		record := objects.ProgressRecord{RecordType: kind}
		for _, input := range []any{record, ProgressRecordToPSObject(&record)} {
			if data, err := s.SerializeRaw(input); err == nil || data != nil {
				t.Errorf("%T with record type %d: got %s, %v, want error", input, kind, data, err)
			}
		}
	}
}

func BenchmarkSerializeProgressRecord(b *testing.B) {
	record := &objects.ProgressRecord{
		ActivityID: 7, ParentActivityID: 2, Activity: "Copy and verify",
		StatusDescription: "Step one", CurrentOperation: "file",
		PercentComplete: 54, SecondsRemaining: 9,
	}
	s := NewSerializer()
	defer s.Close()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.SerializeRaw(record); err != nil {
			b.Fatal(err)
		}
	}
}
