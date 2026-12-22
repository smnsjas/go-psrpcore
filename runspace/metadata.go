package runspace

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// GetCommandMetadata returns metadata for the given command name patterns.
// An empty list requests all commands available on the remote server.
func (p *Pool) GetCommandMetadata(ctx context.Context, names []string) (result []*objects.CommandMetadata, err error) {
	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	request := &serialization.PSObject{Members: map[string]any{
		"Name": names,
		"CommandType": &serialization.PSRPEnum{
			Type:     "System.Management.Automation.CommandTypes",
			Value:    511,
			ToString: "All",
		},
		"Namespace":    []string{},
		"ArgumentList": nil,
	}}
	if len(names) == 0 {
		request.Members["Name"] = []string{"*"}
	}
	ser := serialization.NewSerializer()
	defer ser.Close()
	data, err := ser.SerializeRaw(request)
	if err != nil {
		return nil, fmt.Errorf("serialize metadata request: %w", err)
	}

	msg := messages.NewGetCommandMetadata(p.id, data)
	pl := pipeline.NewWithID(p, p.id, msg.PipelineID)
	transport, err := p.registerPipeline(pl, false)
	if err != nil {
		pl.Fail(err)
		return nil, err
	}
	defer func() {
		if err != nil {
			pl.Fail(err)
		}
	}()
	if sendErr := sendCommand(ctx, transport, pl.ID()); sendErr != nil {
		return nil, fmt.Errorf("start metadata pipeline: %w", sendErr)
	}
	if closer, ok := transport.(interface {
		ClosePipelineContext(context.Context, uuid.UUID) error
	}); ok {
		defer func() {
			if closeErr := closer.ClosePipelineContext(ctx, pl.ID()); closeErr != nil && err == nil {
				err = fmt.Errorf("close metadata pipeline: %w", closeErr)
				result = nil
			}
		}()
	}
	if sendErr := p.sendMessage(ctx, msg); sendErr != nil {
		return nil, fmt.Errorf("send metadata request: %w", sendErr)
	}
	return collectMetadata(ctx, pl)
}

func collectMetadata(ctx context.Context, pl *pipeline.Pipeline) ([]*objects.CommandMetadata, error) {
	records := metadataRecords{expected: -1}
	output, errorRecords := pl.Output(), pl.Error()
	for output != nil || errorRecords != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case _, ok := <-errorRecords:
			if ok {
				return nil, fmt.Errorf("server returned an error while collecting command metadata")
			}
			errorRecords = nil
		case msg, ok := <-output:
			if !ok {
				output = nil
				continue
			}
			if err := records.add(msg.Data); err != nil {
				return nil, err
			}
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-pl.Done():
	}
	if err := pl.Wait(); err != nil {
		return nil, err
	}
	if state := pl.State(); state != pipeline.StateCompleted {
		return nil, fmt.Errorf("metadata pipeline ended in state %s", state)
	}
	if len(records.results) != records.expected {
		return nil, fmt.Errorf("%w: command metadata count %d, received %d",
			ErrProtocolViolation, records.expected, len(records.results))
	}
	return records.results, nil
}

type metadataRecords struct {
	expected int
	results  []*objects.CommandMetadata
}

func (records *metadataRecords) add(data []byte) error {
	obj, err := decodeMetadataObject(data)
	if err != nil {
		return err
	}
	if records.expected == -1 {
		count, ok := psProperty[int32](obj, "Count")
		if !ok || count < 0 {
			return fmt.Errorf("%w: invalid command metadata count", ErrProtocolViolation)
		}
		records.expected = int(count)
		return nil
	}
	if len(records.results) == records.expected {
		return fmt.Errorf("%w: command metadata exceeds count %d", ErrProtocolViolation, records.expected)
	}
	meta, err := parseCommandMetadata(obj)
	if err != nil {
		return err
	}
	records.results = append(records.results, meta)
	return nil
}

func decodeMetadataObject(data []byte) (*serialization.PSObject, error) {
	deser := serialization.NewDeserializer()
	defer deser.Close()
	values, err := deser.Deserialize(data)
	if err != nil {
		return nil, fmt.Errorf("decode command metadata: %w", err)
	}
	if len(values) == 1 {
		if obj, ok := values[0].(*serialization.PSObject); ok {
			return obj, nil
		}
	}
	return nil, fmt.Errorf("%w: expected one command metadata object", ErrProtocolViolation)
}

func parseCommandMetadata(obj *serialization.PSObject) (*objects.CommandMetadata, error) {
	name, _ := psProperty[string](obj, "Name")
	if name == "" {
		return nil, fmt.Errorf("%w: missing command metadata name", ErrProtocolViolation)
	}
	commandType, _ := obj.Get("CommandType")
	if wrapped, ok := commandType.(*serialization.PSObject); ok {
		commandType = wrapped.Value
	}
	kind, ok := commandType.(int32)
	if !ok {
		return nil, fmt.Errorf("%w: invalid command type for %s", ErrProtocolViolation, name)
	}
	meta := &objects.CommandMetadata{Name: name, CommandType: int(kind)}
	value, _ := obj.Get("Parameters")
	params, err := commandParameterMap(value)
	if err != nil {
		return nil, err
	}
	if params == nil {
		return meta, nil
	}
	meta.Parameters = make(map[string]objects.ParameterMetadata, len(params))
	for name, raw := range params {
		param, ok := raw.(*serialization.PSObject)
		if !ok {
			return nil, fmt.Errorf("%w: invalid command parameter %s", ErrProtocolViolation, name)
		}
		paramType, _ := psProperty[string](param, "ParameterType")
		meta.Parameters[name] = objects.ParameterMetadata{Name: name, Type: paramType}
	}
	return meta, nil
}

func commandParameterMap(value any) (map[string]any, error) {
	if obj, ok := value.(*serialization.PSObject); ok {
		value = obj.Value
	}
	switch params := value.(type) {
	case nil:
		return nil, nil
	case map[string]any:
		return params, nil
	case serialization.Dictionary:
		result := make(map[string]any, len(params))
		for _, param := range params {
			name, ok := param.Key.(string)
			if !ok {
				return nil, fmt.Errorf("%w: command parameter name has type %T", ErrProtocolViolation, param.Key)
			}
			result[name] = param.Value
		}
		return result, nil
	default:
		return nil, fmt.Errorf("%w: command parameters have type %T", ErrProtocolViolation, value)
	}
}
