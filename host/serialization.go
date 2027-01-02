package host

import (
	"errors"
	"maps"

	"github.com/google/uuid"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

const (
	callIDField     = "ci"
	methodIDField   = "mi"
	parametersField = "mp"
	exceptionField  = "me"
	resultField     = "mr"
)

// Host messages are a single raw PSRP object. Both directions identify the
// request by its Int64 call ID and the RemoteHostMethodId enum.
func hostMessage(id int64, method MethodID, field string, value any) *serialization.PSObject {
	return &serialization.PSObject{
		OrderedMemberKeys: []string{callIDField, methodIDField, field},
		Members: map[string]any{
			callIDField: id,
			methodIDField: &serialization.PSRPEnum{
				Type:  "System.Management.Automation.Remoting.RemoteHostMethodId",
				Value: int32(method), ToString: method.String(),
			},
			field: value,
		},
	}
}

func hostProperties(obj *serialization.PSObject) map[string]any {
	props := make(map[string]any, len(obj.Properties)+len(obj.Members))
	maps.Copy(props, obj.Properties)
	maps.Copy(props, obj.Members)
	return props
}

func decodeHostMessage(
	data []byte, provider serialization.EncryptionProvider,
) (*serialization.PSObject, int64, MethodID, error) {
	d := serialization.NewDeserializerWithEncryption(provider)
	defer d.Close()
	vals, err := d.Deserialize(data)
	if err != nil {
		return nil, 0, 0, err
	}
	if len(vals) != 1 {
		return nil, 0, 0, errors.New("expected one host message")
	}
	obj, ok := vals[0].(*serialization.PSObject)
	if !ok {
		return nil, 0, 0, errors.New("invalid host message")
	}
	ci, _ := obj.Get(callIDField)
	id, ok := ci.(int64)
	if !ok {
		return nil, 0, 0, errors.New("invalid or missing CallID")
	}
	mi, _ := obj.Get(methodIDField)
	if enum, wrapped := mi.(*serialization.PSObject); wrapped {
		mi = enum.Value
	}
	method, ok := mi.(int32)
	if !ok || method <= 0 {
		return nil, 0, 0, errors.New("invalid or missing MethodID")
	}
	return obj, id, MethodID(method), nil
}

// EncodeRemoteHostCall serializes one host request.
func EncodeRemoteHostCall(call *RemoteHostCall) ([]byte, error) {
	if call == nil || call.MethodID <= 0 {
		return nil, errors.New("invalid host call")
	}
	s := serialization.NewSerializer()
	defer s.Close()
	params, err := encodeParameters(call.MethodParameters, 0)
	if err != nil {
		return nil, err
	}
	return s.SerializeRaw(hostMessage(call.CallID, call.MethodID, parametersField, params))
}

// DecodeRemoteHostCall decodes an unprotected host request.
func DecodeRemoteHostCall(data []byte) (*RemoteHostCall, error) {
	return DecodeRemoteHostCallWithEncryption(data, nil)
}

// DecodeRemoteHostCallWithEncryption uses the pool provider for secure arguments.
func DecodeRemoteHostCallWithEncryption(
	data []byte, provider serialization.EncryptionProvider,
) (*RemoteHostCall, error) {
	obj, id, method, err := decodeHostMessage(data, provider)
	if err != nil {
		return nil, err
	}
	mp, _ := obj.Get(parametersField)
	params, ok := mp.([]any)
	if !ok {
		return nil, errors.New("invalid host method parameters")
	}
	return &RemoteHostCall{CallID: id, MethodID: method, MethodParameters: params}, nil
}

// RequiresEncryption identifies secure prompts before serialization. A general
// prompt can contain a dictionary of fields including passwords.
func RequiresEncryption(response *RemoteHostResponse) bool {
	if response == nil || response.ExceptionRaised || response.ReturnValue == nil {
		return false
	}
	switch response.ReturnValue.(type) {
	case *objects.SecureString, *objects.PSCredential:
		return true
	}
	if fields, ok := response.ReturnValue.(map[string]any); ok {
		for _, value := range fields {
			switch value.(type) {
			case *objects.SecureString, *objects.PSCredential:
				return true
			}
		}
	}
	return false
}

// EncodeRemoteHostResponse encodes a response without a session provider.
func EncodeRemoteHostResponse(response *RemoteHostResponse) ([]byte, error) {
	return EncodeRemoteHostResponseWithEncryption(response, nil)
}

// EncodeRemoteHostResponseWithEncryption returns a method result (mr) or an
// exception (me). A local UI error may contain sensitive data, so send only a
// fixed error record with the original correlation fields.
func EncodeRemoteHostResponseWithEncryption(
	response *RemoteHostResponse, provider serialization.EncryptionProvider,
) ([]byte, error) {
	if response == nil || response.MethodID <= 0 || !requiresResponse(response.CallID, response.MethodID) {
		return nil, errors.New("invalid host response")
	}
	field, value := resultField, response.ReturnValue
	if response.ExceptionRaised {
		field = exceptionField
		value = hostException()
	} else if response.MethodID == MethodIDGetInstanceID {
		if text, ok := value.(string); ok {
			id, err := uuid.Parse(text)
			if err != nil {
				return nil, errors.New("invalid host instance GUID")
			}
			value = id
		}
	}
	encoded, err := encodeParameter(value, 0)
	if err != nil {
		return nil, err
	}
	s := serialization.NewSerializerWithEncryption(provider)
	defer s.Close()
	return s.SerializeRaw(hostMessage(response.CallID, response.MethodID, field, encoded))
}

// DecodeRemoteHostResponse decodes one unprotected response.
func DecodeRemoteHostResponse(data []byte) (*RemoteHostResponse, error) {
	return DecodeRemoteHostResponseWithEncryption(data, nil)
}

// DecodeRemoteHostResponseWithEncryption decodes a response for the given session.
func DecodeRemoteHostResponseWithEncryption(
	data []byte, provider serialization.EncryptionProvider,
) (*RemoteHostResponse, error) {
	obj, id, method, err := decodeHostMessage(data, provider)
	if err != nil {
		return nil, err
	}
	result, hasResult := obj.Get(resultField)
	exception, failed := obj.Get(exceptionField)
	if hasResult && failed {
		return nil, errors.New("conflicting host response fields")
	}
	if failed {
		if _, ok := exception.(*serialization.PSObject); !ok {
			return nil, errors.New("invalid host exception")
		}
		result = exception
	}
	return &RemoteHostResponse{CallID: id, MethodID: method, ExceptionRaised: failed, ReturnValue: result}, nil
}

// Remoting expects flattened error-category fields, even for a local host
// failure. Omitting these makes PowerShell terminate the transport.
func hostException() *serialization.PSObject {
	const failure = "Host operation failed"
	return &serialization.PSObject{Members: map[string]any{
		"Exception":                &serialization.PSObject{Properties: map[string]any{"Message": failure}},
		"FullyQualifiedErrorId":    "RemoteHostCallFailed",
		"TargetObject":             nil,
		"ErrorCategory_Category":   int32(objects.ErrorCategoryNotSpecified),
		"ErrorCategory_Activity":   "",
		"ErrorCategory_Reason":     "HostException",
		"ErrorCategory_TargetName": "",
		"ErrorCategory_TargetType": "",
		"ErrorCategory_Message":    failure,
		"SerializeExtendedInfo":    false,
	}}
}
