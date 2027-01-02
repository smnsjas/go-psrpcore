package runspace

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

// WSMan sends host replies on a separate stream (MS-PSRP 3.1.5.3.5).
// A zero pipeline ID targets the pool. Other transports keep their normal path.
type hostResponseSender interface {
	SendHostResponse(ctx context.Context, pipelineID uuid.UUID, fragments [][]byte) error
}

func isHostResponse(msg *messages.Message) bool {
	return msg.Type == messages.MessageTypeRunspaceHostResponse || msg.Type == messages.MessageTypePipelineHostResponse
}

// Batching is safe only when every message uses the same command and stream.
func canBatch(msgs []*messages.Message) bool {
	if len(msgs) < 2 || msgs[0].PipelineID == uuid.Nil {
		return false
	}
	for _, msg := range msgs {
		if msg.PipelineID != msgs[0].PipelineID || isHostResponse(msg) {
			return false
		}
	}
	return true
}

// sendMessage sends a PSRP message through the transport.
func (p *Pool) sendMessage(ctx context.Context, msg *messages.Message) error {
	return p.sendMessages(ctx, []*messages.Message{msg})
}

// sendMessages serializes writes and batches messages for one pipeline where supported.
func (p *Pool) sendMessages(ctx context.Context, msgs []*messages.Message) error {
	if len(msgs) == 0 {
		return nil
	}
	select {
	case p.sendSlot <- struct{}{}:
		defer func() { <-p.sendSlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	p.mu.RLock()
	transport, state := p.transport, p.state
	p.mu.RUnlock()
	if !canDispatch(state) || state == StateClosing {
		return ErrNotOpen
	}

	if canBatch(msgs) {
		if send := pipelineBatchSender(transport); send != nil {
			return p.sendBatch(ctx, send, msgs[0].PipelineID, msgs)
		}
	}
	return p.writeMessages(ctx, transport, msgs)
}

func (p *Pool) writeMessages(ctx context.Context, transport io.ReadWriter, msgs []*messages.Message) error {
	for _, msg := range msgs {
		if err := ctx.Err(); err != nil {
			return err
		}
		encoded, err := p.encodeFragments(msg)
		if err != nil {
			return err
		}
		if sender, ok := transport.(hostResponseSender); ok && isHostResponse(msg) {
			if err := sender.SendHostResponse(ctx, msg.PipelineID, encoded); err != nil {
				return fmt.Errorf("write host response: %w", err)
			}
			continue
		}
		for _, data := range encoded {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := writeFragment(ctx, transport, msg.PipelineID, data); err != nil {
				return fmt.Errorf("write fragment: %w", err)
			}
		}
	}
	return nil
}

func (p *Pool) sendBatch(
	ctx context.Context, send func(context.Context, uuid.UUID, [][]byte) error,
	pipelineID uuid.UUID, msgs []*messages.Message,
) error {
	var encoded [][]byte
	for _, msg := range msgs {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := p.encodeFragments(msg)
		if err != nil {
			return err
		}
		encoded = append(encoded, data...)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := send(ctx, pipelineID, encoded); err != nil {
		return fmt.Errorf("write fragments (mux batch): %w", err)
	}
	return nil
}

func pipelineBatchSender(transport io.ReadWriter) func(context.Context, uuid.UUID, [][]byte) error {
	if mux, ok := transport.(interface {
		SendPipelineDataBatchContext(context.Context, uuid.UUID, [][]byte) error
	}); ok {
		return mux.SendPipelineDataBatchContext
	}
	if mux, ok := transport.(interface {
		SendPipelineDataBatch(uuid.UUID, [][]byte) error
	}); ok {
		return func(_ context.Context, id uuid.UUID, data [][]byte) error {
			return mux.SendPipelineDataBatch(id, data)
		}
	}
	return nil
}

func writeFragment(ctx context.Context, transport io.ReadWriter, id uuid.UUID, data []byte) error {
	if id != uuid.Nil {
		if mux, ok := transport.(interface {
			SendPipelineDataContext(context.Context, uuid.UUID, []byte) error
		}); ok {
			return mux.SendPipelineDataContext(ctx, id, data)
		}
		if mux, ok := transport.(interface{ SendPipelineData(uuid.UUID, []byte) error }); ok {
			return mux.SendPipelineData(id, data)
		}
	}
	var n int
	var err error
	if writer, ok := transport.(interface {
		WriteContext(context.Context, []byte) (int, error)
	}); ok {
		n, err = writer.WriteContext(ctx, data)
	} else {
		if conn, ok := transport.(interface{ SetWriteDeadline(time.Time) error }); ok && ctx.Done() != nil {
			defer interruptOnCancel(ctx, conn.SetWriteDeadline)()
		}
		n, err = transport.Write(data)
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

// GetCreatePipelineFragments encodes a CREATE_PIPELINE using this pool's object
// sequence. Each slice is one complete fragment for the command transport.
func (p *Pool) GetCreatePipelineFragments(pl *pipeline.Pipeline) ([][]byte, error) {
	msg, err := pl.CreateMessage()
	if err != nil {
		return nil, err
	}
	if msg.RunspaceID != p.id {
		return nil, fmt.Errorf("%w: pipeline belongs to a different pool", ErrInvalidState)
	}
	return p.encodeFragments(msg)
}

func (p *Pool) encodeFragments(msg *messages.Message) ([][]byte, error) {
	frags, err := p.prepareMessage(msg)
	if err != nil {
		return nil, err
	}
	result := make([][]byte, 0, len(frags))
	for _, frag := range frags {
		data, err := frag.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode fragment: %w", err)
		}
		result = append(result, data)
	}
	return result, nil
}

// prepareMessage encodes and fragments a message.
func (p *Pool) prepareMessage(msg *messages.Message) ([]*fragments.Fragment, error) {
	// Encode message
	encoded, err := msg.Encode()
	if err != nil {
		return nil, fmt.Errorf("encode message: %w", err)
	}

	// Only the object allocator is shared by handshake, command and send paths.
	p.fragmentMu.Lock()
	frags, err := p.fragmenter.Fragment(encoded)
	p.fragmentMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("fragment message: %w", err)
	}

	return frags, nil
}
