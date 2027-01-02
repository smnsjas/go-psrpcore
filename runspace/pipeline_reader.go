package runspace

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

// ReceivePipeline dispatches messages from a stream dedicated to pl until the
// pipeline terminates or the stream fails. It is for transports such as WSMan
// that poll each command separately. The caller owns the reader and handles
// failures (including failing pl) so it can preserve transport-specific errors.
//
// Concurrent calls for different pipelines use independent fragment streams.
// A reader without ReadContext must arrange to unblock when ctx is canceled.
func (p *Pool) ReceivePipeline(ctx context.Context, reader io.Reader, pl *pipeline.Pipeline) error {
	if reader == nil || pl == nil {
		return errors.New("missing pipeline or reader")
	}
	if current, ok := p.Pipeline(pl.ID()); !ok || current != pl {
		return fmt.Errorf("%w: pipeline is not registered with this pool", ErrInvalidState)
	}
	p.mu.RLock()
	limit := p.maxReassembledBytes
	p.mu.RUnlock()
	assembler := fragments.NewOrderedAssembler(limit)
	stream := &contextReader{ctx: ctx, reader: reader}
	for pl.Context().Err() == nil {
		msg, err := readMessage(stream, assembler)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		if err := p.validateIncomingIdentity(msg); err != nil {
			return err
		}
		if msg.PipelineID != pl.ID() {
			return fmt.Errorf("%w: message belongs to a different pipeline", ErrProtocolViolation)
		}
		if err := pl.HandleMessage(msg); err != nil {
			return fmt.Errorf("handle pipeline message: %w", err)
		}
	}
	return nil
}
