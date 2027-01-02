package runspace

import (
	"context"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// MetadataQuery selects commands by wildcard names, namespaces and a signed
// CommandTypes mask. A nil mask requests all types. Arguments select dynamic
// parameters on the remote command.
type MetadataQuery struct {
	Names       []string
	Namespaces  []string
	CommandType *int32
	Arguments   []any
}

// GetCommandMetadata returns metadata for the given command name patterns.
// An empty list requests all commands available on the remote server.
func (p *Pool) GetCommandMetadata(ctx context.Context, names []string) ([]*objects.CommandMetadata, error) {
	return p.QueryCommandMetadata(ctx, MetadataQuery{Names: names})
}

func (q MetadataQuery) request() *serialization.PSObject {
	kind := &serialization.PSRPEnum{
		Type: "System.Management.Automation.CommandTypes", Value: 511, ToString: "All",
	}
	if q.CommandType != nil {
		kind.Value = *q.CommandType
		kind.ToString = strconv.FormatInt(int64(kind.Value), 10)
	}
	if len(q.Names) == 0 {
		q.Names = []string{"*"}
	}
	if q.Namespaces == nil {
		q.Namespaces = []string{}
	}
	var args any
	if q.Arguments != nil {
		args = q.Arguments
	}
	return &serialization.PSObject{Members: map[string]any{
		"Name": q.Names, "CommandType": kind,
		"Namespace": q.Namespaces, "ArgumentList": args,
	}}
}

// QueryCommandMetadata returns matching metadata on a dedicated pipeline.
func (p *Pool) QueryCommandMetadata(
	ctx context.Context, query MetadataQuery,
) (result []*objects.CommandMetadata, err error) {
	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	ser := serialization.NewSerializerWithEncryption(p.EncryptionProvider())
	defer ser.Close()
	data, err := ser.SerializeRaw(query.request())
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
	if err := records.receive(ctx, pl); err != nil {
		return nil, err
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

// Metadata only returns command descriptions, but the pool dispatcher sends
// every stream synchronously. Unread diagnostics can prevent it from delivering
// both the result and the final pipeline state.
//
//nolint:gocyclo // A single select drains seven streams and disables each on close.
func (records *metadataRecords) receive(ctx context.Context, pl *pipeline.Pipeline) error {
	output, errorRecords := pl.Output(), pl.Error()
	warnings, verbose, debug := pl.Warning(), pl.Verbose(), pl.Debug()
	progress, information := pl.Progress(), pl.Information()
	for output != nil || errorRecords != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-errorRecords:
			if ok {
				return fmt.Errorf("server returned an error while collecting command metadata")
			}
			errorRecords = nil
		case msg, ok := <-output:
			if !ok {
				output = nil
				continue
			}
			if err := records.add(msg.Data); err != nil {
				return err
			}
		case _, ok := <-warnings:
			if !ok {
				warnings = nil
			}
		case _, ok := <-verbose:
			if !ok {
				verbose = nil
			}
		case _, ok := <-debug:
			if !ok {
				debug = nil
			}
		case _, ok := <-progress:
			if !ok {
				progress = nil
			}
		case _, ok := <-information:
			if !ok {
				information = nil
			}
		}
	}
	return nil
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
	if err := metadataField(obj, "Namespace", &meta.Namespace); err != nil {
		return nil, err
	}
	if err := metadataField(obj, "ResolvedCommandName", &meta.ResolvedCommandName); err != nil {
		return nil, err
	}
	if value, _ := obj.Get("HelpUri"); value != nil {
		uri, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("%w: HelpUri has type %T", ErrProtocolViolation, value)
		}
		meta.HelpURI = &uri
	}
	var err error
	meta.OutputTypes, err = metadataStrings(obj, "OutputType")
	if err != nil {
		return nil, err
	}
	value, _ := obj.Get("Parameters")
	params, err := commandParameterMap(value)
	if err != nil {
		return nil, err
	}
	if params == nil {
		return meta, nil
	}
	meta.Parameters = make(map[string]objects.ParameterMetadata, len(params))
	for key, raw := range params {
		param, err := parseParameterMetadata(key, raw)
		if err != nil {
			return nil, err
		}
		meta.Parameters[key] = param
	}
	return meta, nil
}

func parseParameterMetadata(name string, raw any) (objects.ParameterMetadata, error) {
	var result objects.ParameterMetadata
	param, ok := raw.(*serialization.PSObject)
	if !ok || name == "" {
		return result, fmt.Errorf("%w: invalid command parameter %q", ErrProtocolViolation, name)
	}
	if n, present := param.Get("Name"); present && n != name {
		return result, fmt.Errorf("%w: parameter name does not match dictionary key %q", ErrProtocolViolation, name)
	}
	result.Name = name
	if err := metadataField(param, "ParameterType", &result.Type); err != nil {
		return result, err
	}
	if err := metadataField(param, "SwitchParameter", &result.SwitchParameter); err != nil {
		return result, err
	}
	if err := metadataField(param, "IsDynamic", &result.IsDynamic); err != nil {
		return result, err
	}
	var err error
	result.Aliases, err = metadataStrings(param, "Aliases")
	return result, err
}

// A peer may omit optional fields. A malformed value must not silently become
// an empty string or false.
func metadataField[T string | bool](obj *serialization.PSObject, field string, dest *T) error {
	raw, present := obj.Get(field)
	if !present || raw == nil {
		return nil
	}
	value, ok := raw.(T)
	if !ok {
		return fmt.Errorf("%w: %s has type %T", ErrProtocolViolation, field, raw)
	}
	*dest = value
	return nil
}

// Missing and null lists remain nil. A present empty list stays distinct.
func metadataStrings(obj *serialization.PSObject, field string) ([]string, error) {
	value, _ := obj.Get(field)
	if value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s has type %T", ErrProtocolViolation, field, value)
	}
	names := make([]string, len(items))
	for i, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%w: %s[%d] has type %T", ErrProtocolViolation, field, i, item)
		}
		names[i] = text
	}
	return names, nil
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
