//nolint:lll // Test data XML strings are inherently long
package host

import (
	"strings"
	"testing"
)

func TestEncodeDecodeRemoteHostCall(t *testing.T) {
	tests := []struct {
		name string
		call *RemoteHostCall
	}{
		{
			name: "ReadLine with no parameters",
			call: &RemoteHostCall{
				CallID:           1,
				MethodID:         MethodIDReadLine,
				MethodParameters: []interface{}{},
			},
		},
		{
			name: "WriteErrorLine with string parameter",
			call: &RemoteHostCall{
				CallID:           2,
				MethodID:         MethodIDWriteErrorLine,
				MethodParameters: []interface{}{mockErrorLine},
			},
		},
		{
			name: "PromptForChoice with multiple parameters",
			call: &RemoteHostCall{
				CallID:   3,
				MethodID: MethodIDPromptForChoice,
				MethodParameters: []interface{}{
					"Choose an option",
					"Please select",
					[]interface{}{choiceYes, choiceNo},
					int32(0),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Encode
			encoded, err := EncodeRemoteHostCall(tt.call)
			if err != nil {
				t.Fatalf("EncodeRemoteHostCall failed: %v", err)
			}

			if !strings.HasPrefix(string(encoded), "<Obj ") || !strings.Contains(string(encoded), `N="mi"`) {
				t.Error("expected a raw host object with a method ID")
			}
			// Decode
			decoded, err := DecodeRemoteHostCall(encoded)
			if err != nil {
				t.Fatalf("DecodeRemoteHostCall failed: %v", err)
			}

			// Verify CallID
			if decoded.CallID != tt.call.CallID {
				t.Errorf("expected CallID %d, got %d", tt.call.CallID, decoded.CallID)
			}

			// Verify MethodID
			if decoded.MethodID != tt.call.MethodID {
				t.Errorf("expected MethodID %d, got %d", tt.call.MethodID, decoded.MethodID)
			}

			// Verify parameter count
			if len(decoded.MethodParameters) != len(tt.call.MethodParameters) {
				t.Errorf("expected %d parameters, got %d", len(tt.call.MethodParameters), len(decoded.MethodParameters))
			}
		})
	}
}

func TestEncodeDecodeRemoteHostResponse(t *testing.T) {
	tests := []struct {
		name     string
		response *RemoteHostResponse
	}{
		{
			name: "Success response with string return value",
			response: &RemoteHostResponse{
				MethodID:        MethodIDReadLine,
				CallID:          1,
				ExceptionRaised: false,
				ReturnValue:     "user input",
			},
		},
		{
			name: "Success response with int return value",
			response: &RemoteHostResponse{
				MethodID:        MethodIDReadLine,
				CallID:          2,
				ExceptionRaised: false,
				ReturnValue:     int32(42),
			},
		},
		{
			name: "Exception response",
			response: &RemoteHostResponse{
				MethodID:        MethodIDReadLine,
				CallID:          3,
				ExceptionRaised: true,
				ReturnValue:     "Operation failed",
			},
		},
		{
			name: "Response with nil return value",
			response: &RemoteHostResponse{
				MethodID:        MethodIDReadLine,
				CallID:          4,
				ExceptionRaised: false,
				ReturnValue:     nil,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Encode
			encoded, err := EncodeRemoteHostResponse(tt.response)
			if err != nil {
				t.Fatalf("EncodeRemoteHostResponse failed: %v", err)
			}

			if !strings.HasPrefix(string(encoded), "<Obj ") || !strings.Contains(string(encoded), `N="mi"`) {
				t.Error("expected a raw host object with a method ID")
			}
			// Decode
			decoded, err := DecodeRemoteHostResponse(encoded)
			if err != nil {
				t.Fatalf("DecodeRemoteHostResponse failed: %v", err)
			}

			// Verify CallID
			if decoded.CallID != tt.response.CallID {
				t.Errorf("expected CallID %d, got %d", tt.response.CallID, decoded.CallID)
			}

			// Verify ExceptionRaised
			if decoded.ExceptionRaised != tt.response.ExceptionRaised {
				t.Errorf("expected ExceptionRaised %v, got %v", tt.response.ExceptionRaised, decoded.ExceptionRaised)
			}

			// Verify ReturnValue (basic check - exact value depends on serialization round-trip)
			if tt.response.ReturnValue == nil {
				if decoded.ReturnValue != nil {
					t.Errorf("expected nil ReturnValue, got %v", decoded.ReturnValue)
				}
			} else {
				if decoded.ReturnValue == nil {
					t.Error("expected non-nil ReturnValue")
				}
			}
		})
	}
}

func TestInvalidHostMessages(t *testing.T) {
	for name, data := range map[string]string{
		"empty":           "",
		"invalid XML":     "not xml",
		"missing call ID": `<Obj RefId="0"><MS><I32 N="mi">11</I32><Obj N="mp" RefId="1"><LST /></Obj></MS></Obj>`,
		"invalid call ID": `<Obj RefId="0"><MS><S N="ci">invalid</S><I32 N="mi">11</I32></MS></Obj>`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeRemoteHostCall([]byte(data)); err == nil {
				t.Error("accepted invalid call")
			}
			if _, err := DecodeRemoteHostResponse([]byte(data)); err == nil {
				t.Error("accepted invalid response")
			}
		})
	}
}

func TestRoundTripComplexCall(t *testing.T) {
	// Test with a complex PromptForCredential call
	call := &RemoteHostCall{
		CallID:   100,
		MethodID: MethodIDPromptForCredential1,
		MethodParameters: []interface{}{
			"Enter Credentials",
			"Please provide your credentials",
			promptUser,
			"target.example.com",
		},
	}

	// Encode
	encoded, err := EncodeRemoteHostCall(call)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}

	// Decode
	decoded, err := DecodeRemoteHostCall(encoded)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}

	// Verify
	if decoded.CallID != call.CallID {
		t.Errorf("CallID mismatch: expected %d, got %d", call.CallID, decoded.CallID)
	}
	if decoded.MethodID != call.MethodID {
		t.Errorf("MethodID mismatch: expected %d, got %d", call.MethodID, decoded.MethodID)
	}
	if len(decoded.MethodParameters) != 4 {
		t.Errorf("expected 4 parameters, got %d", len(decoded.MethodParameters))
	}
}

// Phase 4: Additional error path tests

func TestDecodeRemoteHostCall_MissingMethodID(t *testing.T) {
	// Valid XML with CallID but missing MethodID (mi)
	data := []byte(`<?xml version="1.0"?><Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><Obj RefId="0"><MS><I64 N="ci">1</I64></MS></Obj></Objs>`)
	_, err := DecodeRemoteHostCall(data)
	if err == nil {
		t.Error("expected error for missing MethodID")
	}
	if !strings.Contains(err.Error(), "MethodID") {
		t.Errorf("error should mention MethodID, got: %v", err)
	}
}

func TestDecodeRemoteHostCall_InvalidCallIDType(t *testing.T) {
	// CallID as string instead of integer
	data := []byte(`<?xml version="1.0"?><Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><Obj RefId="0"><MS><S N="ci">invalid</S><I32 N="mi">11</I32></MS></Obj></Objs>`)
	_, err := DecodeRemoteHostCall(data)
	if err == nil {
		t.Error("expected error for invalid CallID type")
	}
}

func TestDecodeRemoteHostCall_InvalidMethodIDType(t *testing.T) {
	// MethodID as string instead of integer
	data := []byte(`<?xml version="1.0"?><Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><Obj RefId="0"><MS><I64 N="ci">1</I64><S N="mi">invalid</S></MS></Obj></Objs>`)
	_, err := DecodeRemoteHostCall(data)
	if err == nil {
		t.Error("expected error for invalid MethodID type")
	}
}

func TestDecodeRemoteHostCall_InvalidMethodParametersType(t *testing.T) {
	// MethodParameters as string instead of list
	data := []byte(`<?xml version="1.0"?><Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><Obj RefId="0"><MS><I64 N="ci">1</I64><I32 N="mi">11</I32><S N="mp">invalid</S></MS></Obj></Objs>`)
	_, err := DecodeRemoteHostCall(data)
	if err == nil {
		t.Error("expected error for invalid MethodParameters type")
	}
}

func TestDecodeRemoteHostResponse_InvalidException(t *testing.T) {
	data := []byte(`<Obj RefId="0"><MS><I64 N="ci">1</I64><I32 N="mi">11</I32><S N="me">invalid</S></MS></Obj>`)
	if _, err := DecodeRemoteHostResponse(data); err == nil {
		t.Error("accepted a string in place of an exception record")
	}
}

func TestHostResponseWireContract(t *testing.T) {
	raw := []byte(`<Obj RefId="0"><MS><I64 N="ci">9</I64><Obj N="mi" RefId="1"><TN RefId="0"><T>System.Management.Automation.Remoting.RemoteHostMethodId</T><T>System.Enum</T></TN><ToString>ReadLine</ToString><I32>11</I32></Obj><Obj N="mp" RefId="2"><LST /></Obj></MS></Obj>`)
	call, err := DecodeRemoteHostCall(raw)
	if err != nil || call.MethodID != MethodIDReadLine || call.CallID != 9 {
		t.Fatalf("enum decode: %v", err)
	}
	response := NewCallbackHandler(NewNullHost()).HandleCall(call)
	response.ExceptionRaised = true
	const localOnly = "local dialog contents"
	response.ReturnValue = localOnly
	wire, err := EncodeRemoteHostResponse(response)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(wire)
	if !strings.Contains(encoded, `N="me"`) || strings.Contains(encoded, localOnly) || strings.Contains(encoded, `N="mr"`) {
		t.Error("invalid exception response or local detail leaked")
	}
	response.CallID = -100
	if _, encodeErr := EncodeRemoteHostResponse(response); encodeErr == nil {
		t.Error("accepted a void response")
	}
}

func TestHostResponseMethods(t *testing.T) {
	// Literal identifiers from the return value column of MS-PSRP 2.2.3.17.
	for id := MethodID(1); id <= 56; id++ {
		want := true
		switch id {
		case 6, 7, 8, 9, 10, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22,
			28, 30, 32, 34, 36, 38, 40, 42, 47, 48, 49, 51, 52, 53:
			want = false
		}
		call := &RemoteHostCall{MethodID: id, CallID: 7}
		if call.RequiresResponse() != want {
			t.Errorf("method %d: response required = %t, want %t", id, !want, want)
		}
		resp := &RemoteHostResponse{MethodID: id, CallID: 7, ExceptionRaised: true}
		if _, err := EncodeRemoteHostResponse(resp); (err == nil) != want {
			t.Errorf("method %d: response allowed = %t, want %t", id, err == nil, want)
		}
	}
}

func TestDecodeRemoteHostResponse_MissingMethod(t *testing.T) {
	if _, err := DecodeRemoteHostResponse([]byte(`<Obj RefId="0"><MS><I64 N="ci">1</I64></MS></Obj>`)); err == nil {
		t.Error("accepted response without method ID")
	}
}

func TestHostIdentityResultsUseWireTypes(t *testing.T) {
	h := NewCallbackHandler(NewNullHost())
	for method, tag := range map[MethodID]string{MethodIDGetVersion: "<Version ", MethodIDGetInstanceID: "<G "} {
		response := h.HandleCall(&RemoteHostCall{MethodID: method, CallID: 1})
		data, err := EncodeRemoteHostResponse(response)
		if err != nil || !strings.Contains(string(data), tag) {
			t.Fatalf("%s has wrong wire type: %s, %v", method, data, err)
		}
	}
}
