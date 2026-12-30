package serialization

import (
	"encoding/xml"
	"fmt"

	"github.com/smnsjas/go-psrpcore/objects"
)

const (
	progressActivity          = "Activity"
	progressActivityID        = "ActivityId"
	progressStatusDescription = "StatusDescription"
	progressCurrentOperation  = "CurrentOperation"
	progressParentActivityID  = "ParentActivityId"
	progressPercentComplete   = "PercentComplete"
	progressSecondsRemaining  = "SecondsRemaining"
	progressTypeProcessing    = "Processing"
	progressTypeCompleted     = "Completed"
)

// ProgressRecordToPSObject builds the PSRP progress message described in MS-PSRP 2.2.5.1.25.
// An empty CurrentOperation is encoded as Nil. To send an explicit empty string,
// set Members["CurrentOperation"] on the returned object to "".
// Unsupported record types cause serialization of the result to fail.
func ProgressRecordToPSObject(record *objects.ProgressRecord) *PSObject {
	fields, err := progressRecordFields(record)
	if err != nil {
		return &PSObject{encodeErr: err}
	}
	return remotingProperties(fields[:]...)
}

// Write the fixed member sequence directly to avoid building and walking a PSObject map.
func (s *Serializer) serializeProgressRecord(record *objects.ProgressRecord, name *string) error {
	fields, err := progressRecordFields(record)
	if err != nil {
		return err
	}
	s.startObject(s.refCounter, name)
	s.refCounter++
	s.startElement(elemMemberSet, nil)
	for _, field := range fields {
		if err := s.serializeProperty(field.name, field.value); err != nil {
			return err
		}
	}
	s.endElement(elemMemberSet)
	s.endElement("Obj")
	return nil
}

func progressRecordFields(record *objects.ProgressRecord) ([8]remotingProperty, error) {
	names := [...]string{
		objects.ProgressRecordTypeProcessing: progressTypeProcessing,
		objects.ProgressRecordTypeCompleted:  progressTypeCompleted,
	}
	kind := record.RecordType
	if kind < 0 || int(kind) >= len(names) {
		return [8]remotingProperty{}, fmt.Errorf("unsupported progress record type %d", kind)
	}
	var operation any
	if record.CurrentOperation != "" {
		operation = record.CurrentOperation
	}
	return [...]remotingProperty{
		{progressActivity, record.Activity},
		{progressActivityID, safeInt32(record.ActivityID)},
		{progressStatusDescription, record.StatusDescription},
		{progressCurrentOperation, operation},
		{progressParentActivityID, safeInt32(record.ParentActivityID)},
		{progressPercentComplete, safeInt32(record.PercentComplete)},
		{"Type", &PSRPEnum{
			Type:     "System.Management.Automation.ProgressRecordType",
			Value:    safeInt32(int(kind)),
			ToString: names[kind],
		}},
		{progressSecondsRemaining, safeInt32(record.SecondsRemaining)},
	}, nil
}

func (d *Deserializer) deserializeProgressRecord(se xml.StartElement) (*PSObject, error) {
	var record struct {
		Activity          string  `xml:"AV"`
		ActivityID        int32   `xml:"AI"`
		CurrentOperation  *string `xml:"S"`
		ParentActivityID  int32   `xml:"PI"`
		PercentComplete   int32   `xml:"PC"`
		RecordType        string  `xml:"T"`
		SecondsRemaining  int32   `xml:"SR"`
		StatusDescription string  `xml:"SD"`
	}
	if err := d.dec.DecodeElement(&record, &se); err != nil {
		return nil, fmt.Errorf("decode progress record: %w", err)
	}
	out := &PSObject{
		TypeNames: []string{typeNameProgressRecord, typeNameObject},
		Properties: map[string]any{
			progressActivityID:       record.ActivityID,
			progressCurrentOperation: nil,
			progressParentActivityID: record.ParentActivityID,
			progressPercentComplete:  record.PercentComplete,
			progressSecondsRemaining: record.SecondsRemaining,
		},
	}
	for _, field := range []struct {
		name string
		text *string
	}{
		{progressActivity, &record.Activity},
		{progressStatusDescription, &record.StatusDescription},
		{progressCurrentOperation, record.CurrentOperation},
	} {
		if field.text != nil {
			decoded, err := decodeCLIXMLString(*field.text)
			if err != nil {
				return nil, fmt.Errorf("decode progress record %s: %w", field.name, err)
			}
			out.Properties[field.name] = decoded
		}
	}
	switch record.RecordType {
	case progressTypeProcessing:
		out.Properties["RecordType"] = int32(0)
	case progressTypeCompleted:
		out.Properties["RecordType"] = int32(1)
	default:
		return nil, fmt.Errorf("invalid progress record type %q", record.RecordType)
	}
	return out, nil
}
