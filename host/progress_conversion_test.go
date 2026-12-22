package host

import (
	"testing"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

const (
	progressStatusKey           = "StatusDescription"
	progressTypeName            = "System.Management.Automation.ProgressRecord"
	testActivity                = "Test Progress"
	progressActivityIDKey       = "ActivityId"
	progressParentActivityIDKey = "ParentActivityId"
	progressActivityKey         = "Activity"
	progressCurrentOperationKey = "CurrentOperation"
	progressPercentCompleteKey  = "PercentComplete"
	progressSecondsRemainingKey = "SecondsRemaining"
	progressRecordTypeKey       = "RecordType"
)

func TestConvertToProgressRecord(t *testing.T) {
	const downloadOperation = "Downloading Az.Accounts"
	const installActivity = "Installing modules"
	const moduleStatus = "Module 3 of 10"
	const deploymentActivity = "Deployment"
	tests := []struct {
		name    string
		input   interface{}
		want    *objects.ProgressRecord
		wantErr bool
	}{
		{
			name: "PSObject with all fields",
			input: &serialization.PSObject{
				TypeNames: []string{progressTypeName},
				Properties: map[string]interface{}{
					progressActivityIDKey:       int32(1),
					progressParentActivityIDKey: int32(0),
					progressActivityKey:         installActivity,
					progressStatusKey:           moduleStatus,
					progressCurrentOperationKey: downloadOperation,
					progressPercentCompleteKey:  int32(30),
					progressSecondsRemainingKey: int32(120),
					progressRecordTypeKey:       int32(0), // Processing
				},
			},
			want: &objects.ProgressRecord{
				ActivityID:        1,
				ParentActivityID:  0,
				Activity:          installActivity,
				StatusDescription: moduleStatus,
				CurrentOperation:  downloadOperation,
				PercentComplete:   30,
				SecondsRemaining:  120,
				RecordType:        objects.ProgressRecordTypeProcessing,
			},
			wantErr: false,
		},
		{
			name: "Map with minimal fields",
			input: map[string]interface{}{
				progressActivityIDKey: int32(5),
				progressActivityKey:   testActivity,
			},
			want: &objects.ProgressRecord{
				ActivityID:       5,
				ParentActivityID: -1,
				Activity:         testActivity,
				PercentComplete:  -1,
				SecondsRemaining: -1,
				RecordType:       objects.ProgressRecordTypeProcessing,
			},
			wantErr: false,
		},
		{
			name: "Completed progress record",
			input: &serialization.PSObject{
				Properties: map[string]interface{}{
					progressActivityIDKey:      int32(10),
					progressActivityKey:        deploymentActivity,
					progressRecordTypeKey:      int32(1), // Completed
					progressPercentCompleteKey: int32(100),
				},
			},
			want: &objects.ProgressRecord{
				ActivityID:       10,
				ParentActivityID: -1,
				Activity:         deploymentActivity,
				PercentComplete:  100,
				SecondsRemaining: -1,
				RecordType:       objects.ProgressRecordTypeCompleted,
			},
			wantErr: false,
		},
		{
			name:    "Invalid type",
			input:   "not a PSObject",
			want:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := convertToProgressRecord(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("convertToProgressRecord() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr {
				return
			}

			if got.ActivityID != tt.want.ActivityID {
				t.Errorf("ActivityId = %d, want %d", got.ActivityID, tt.want.ActivityID)
			}
			if got.ParentActivityID != tt.want.ParentActivityID {
				t.Errorf("ParentActivityId = %d, want %d", got.ParentActivityID, tt.want.ParentActivityID)
			}
			if got.Activity != tt.want.Activity {
				t.Errorf("Activity = %q, want %q", got.Activity, tt.want.Activity)
			}
			if got.StatusDescription != tt.want.StatusDescription {
				t.Errorf("StatusDescription = %q, want %q", got.StatusDescription, tt.want.StatusDescription)
			}
			if got.CurrentOperation != tt.want.CurrentOperation {
				t.Errorf("CurrentOperation = %q, want %q", got.CurrentOperation, tt.want.CurrentOperation)
			}
			if got.PercentComplete != tt.want.PercentComplete {
				t.Errorf("PercentComplete = %d, want %d", got.PercentComplete, tt.want.PercentComplete)
			}
			if got.SecondsRemaining != tt.want.SecondsRemaining {
				t.Errorf("SecondsRemaining = %d, want %d", got.SecondsRemaining, tt.want.SecondsRemaining)
			}
			if got.RecordType != tt.want.RecordType {
				t.Errorf("RecordType = %d, want %d", got.RecordType, tt.want.RecordType)
			}
		})
	}
}

func TestRemoteProgressCompleted(t *testing.T) {
	record, err := convertToProgressRecord(&serialization.PSObject{Members: map[string]any{
		"Type": &serialization.PSObject{Value: int32(1)},
	}})
	if err != nil || record.RecordType != objects.ProgressRecordTypeCompleted {
		t.Fatalf("missing progress completion: %v", err)
	}
}
