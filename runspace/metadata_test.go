package runspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

const (
	commandTypeField  = "CommandType"
	argumentListField = "ArgumentList"
	metadataName      = "Name"
	metadataNamespace = "Namespace"
)

func TestGetCommandMetadata(t *testing.T) {
	t.Run("default capacity", func(t *testing.T) { testGetCommandMetadata(t, 0) })
	t.Run("single record", func(t *testing.T) { testGetCommandMetadata(t, 1) })
}

func testGetCommandMetadata(t *testing.T, capacity int) {
	t.Helper()
	client, server := net.Pipe()
	defer func() {
		_ = client.Close()
		_ = server.Close()
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	pool := NewWithContext(ctx, client, uuid.New())
	if err := pool.SetPipelineChannelCapacity(capacity); err != nil {
		t.Fatal(err)
	}
	pool.ResumeOpened()
	pool.StartDispatchLoop()

	const pattern = "Get-Pro*"
	peer := make(chan error, 1)
	go func() { peer <- emitMetadataReply(ctx, server, pool.ID(), pattern, pool.PipelineChannelCapacity()+1) }()

	results, err := pool.GetCommandMetadata(ctx, []string{pattern})
	select {
	case peerErr := <-peer:
		if peerErr != nil {
			t.Fatal(peerErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("received %d metadata records, want 1", len(results))
	}
	const id = "Id"
	want := &objects.CommandMetadata{
		Name: "Get-Process", CommandType: 8, Namespace: "Test",
		OutputTypes: []string{"Process", "String"},
		Parameters: map[string]objects.ParameterMetadata{
			id: {Name: id, Type: "System.Int32", Aliases: []string{"PID"}, IsDynamic: true},
		},
	}
	if !reflect.DeepEqual(results[0], want) {
		t.Fatalf("metadata = %+v, want %+v", results[0], want)
	}
	if active := pool.GetActivePipelineIDs(); len(active) != 0 {
		t.Fatalf("metadata pipeline remained registered: %v", active)
	}
	if err := pool.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func emitMetadataReply(ctx context.Context, server net.Conn, poolID uuid.UUID, pattern string, perStream int) error {
	request, err := readMessage(contextReader{ctx, server}, fragments.NewOrderedAssembler(0))
	if err != nil {
		return err
	}
	if request.Destination != messages.DestinationServer || request.Type != messages.MessageTypeGetCommandMetadata ||
		request.RunspaceID != poolID || request.PipelineID == uuid.Nil {
		return fmt.Errorf("invalid metadata request header: %+v", request)
	}
	obj, err := decodeMetadataObject(request.Data)
	if err != nil {
		return err
	}
	names, ok := psProperty[[]any](obj, metadataName)
	if !ok || len(names) != 1 || names[0] != pattern {
		return fmt.Errorf("unexpected metadata search patterns: %v", names)
	}
	for _, name := range []string{commandTypeField, metadataNamespace, argumentListField} {
		if _, ok := obj.Get(name); !ok {
			return fmt.Errorf("metadata request missing %s", name)
		}
	}

	count := []byte(`<Obj RefId="0"><MS><I32 N="Count">1</I32></MS></Obj>`)
	meta := []byte(`<Obj RefId="0"><MS><S N="Name">Get-Process</S>` +
		`<S N="Namespace">Test</S><Nil N="HelpUri"/><Obj N="OutputType" RefId="4"><LST><S>Process</S><S>String</S></LST></Obj>` +
		`<Obj N="CommandType" RefId="1"><ToString>Cmdlet</ToString><I32>8</I32></Obj>` +
		`<Obj N="Parameters" RefId="2"><TN RefId="0"><T>System.Collections.Generic.Dictionary</T></TN>` +
		`<DCT><En><S N="Key">Id</S>` +
		`<Obj N="Value" RefId="3"><Props><S N="ParameterType">System.Int32</S><B N="IsDynamic">true</B>` +
		`<Obj N="Aliases" RefId="5"><LST><S>PID</S></LST></Obj></Props></Obj>` +
		`</En></DCT></Obj></MS></Obj>`)
	// Diagnostic records must not stall the dispatcher before the metadata.
	var reply []*messages.Message
	for _, kind := range []messages.MessageType{
		messages.MessageTypeWarningRecord, messages.MessageTypeVerboseRecord, messages.MessageTypeDebugRecord,
		messages.MessageTypeProgressRecord, messages.MessageTypeInformationRecord,
	} {
		for range perStream {
			reply = append(reply, &messages.Message{
				Destination: messages.DestinationClient, Type: kind, RunspaceID: poolID,
				PipelineID: request.PipelineID, Data: []byte(`<S>diagnostic</S>`),
			})
		}
	}
	reply = append(reply,
		messages.NewPipelineOutput(poolID, request.PipelineID, count),
		messages.NewPipelineOutput(poolID, request.PipelineID, meta),
		messages.NewPipelineState(poolID, request.PipelineID, messages.PipelineStateCompleted, nil),
	)
	return sendPeerMessages(server, reply...)
}

func TestMalformedCommandMetadata(t *testing.T) {
	for field, value := range map[string]any{
		metadataNamespace:     true,
		"ResolvedCommandName": int32(1),
		"HelpUri":             false,
		"OutputType":          []any{int32(42)},
		"Parameters":          map[string]any{"Id": &serialization.PSObject{Members: map[string]any{"Aliases": true}}},
	} {
		obj := &serialization.PSObject{Members: map[string]any{metadataName: "Get-Item", commandTypeField: int32(8), field: value}}
		if _, err := parseCommandMetadata(obj); !errors.Is(err, ErrProtocolViolation) {
			t.Errorf("invalid %s returned %v", field, err)
		}
	}
	for field, value := range map[string]any{
		metadataName: "Different", "ParameterType": false, "IsDynamic": "False", "SwitchParameter": int32(0),
	} {
		param := &serialization.PSObject{Properties: map[string]any{field: value}}
		if _, err := parseParameterMetadata("Id", param); !errors.Is(err, ErrProtocolViolation) {
			t.Errorf("invalid parameter %s returned %v", field, err)
		}
	}
}

func TestMetadataQueryFields(t *testing.T) {
	const getPattern, setPattern, namespacePattern, argValue = "Get-*", "Set-*", "Module*", "item"
	ser := serialization.NewSerializer()
	defer ser.Close()
	for _, tc := range []struct {
		query             MetadataQuery
		mask              int32
		names, namespaces []any
		args              any
	}{
		{MetadataQuery{}, 511, []any{"*"}, []any{}, nil},
		{MetadataQuery{CommandType: new(int32(0)), Arguments: []any{}}, 0, []any{"*"}, []any{}, []any{}},
		{MetadataQuery{
			Names: []string{getPattern, setPattern}, Namespaces: []string{namespacePattern},
			CommandType: new(int32(-1)), Arguments: []any{int32(8), argValue, nil},
		}, -1, []any{getPattern, setPattern}, []any{namespacePattern}, []any{int32(8), argValue, nil}},
	} {
		data, err := ser.SerializeRaw(tc.query.request())
		if err != nil {
			t.Fatal(err)
		}
		obj, err := decodeMetadataObject(data)
		if err != nil {
			t.Fatal(err)
		}
		if kind, ok := psProperty[*serialization.PSObject](obj, commandTypeField); !ok || kind.Value != tc.mask {
			t.Fatalf("want command mask %d in %s", tc.mask, data)
		}
		for key, want := range map[string]any{metadataName: tc.names, metadataNamespace: tc.namespaces, argumentListField: tc.args} {
			if got, ok := obj.Get(key); !ok || !reflect.DeepEqual(got, want) {
				t.Errorf("%s = %#v, want %#v", key, got, want)
			}
		}
	}
}

func sendPeerMessages(w io.Writer, msgs ...*messages.Message) error {
	peer := newMockTransport()
	for _, m := range msgs {
		if err := peer.queueMessage(m); err != nil {
			return err
		}
	}
	_, err := peer.readBuf.WriteTo(w)
	return err
}
