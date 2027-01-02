package runspace

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

func TestReceivePipeline(t *testing.T) {
	poolID, id := uuid.New(), uuid.New()
	for _, tc := range []struct {
		name           string
		pool, pipeline uuid.UUID
		want           error
	}{
		{"complete", poolID, id, nil},
		{"missing pool", uuid.Nil, id, ErrProtocolViolation},
		{"different pool", uuid.New(), id, ErrProtocolViolation},
		{"different command", poolID, uuid.New(), ErrProtocolViolation},
		{"missing command", poolID, uuid.Nil, ErrProtocolViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(newMockTransport(), poolID)
			p.ResumeOpened()
			pl := pipeline.NewWithID(p, poolID, id)
			t.Cleanup(pl.Cancel)
			r := newMockTransport()
			r.fragmenter = fragments.NewFragmenter(40)
			for _, msg := range []*messages.Message{
				{Destination: messages.DestinationClient, Type: messages.MessageTypePipelineOutput, RunspaceID: tc.pool, PipelineID: tc.pipeline, Data: []byte("<S>ready</S>")},
				{Destination: messages.DestinationClient, Type: messages.MessageTypePipelineState, RunspaceID: poolID, PipelineID: id, Data: []byte("<I32>4</I32>")},
			} {
				if err := r.queueMessage(msg); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.ReceivePipeline(t.Context(), r, pl); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("unregistered pipeline: %v", err)
			}
			if err := p.AdoptPipeline(pl); err != nil {
				t.Fatal(err)
			}
			if err := p.ReceivePipeline(t.Context(), r, pl); !errors.Is(err, tc.want) {
				t.Fatalf("receive = %v, want %v", err, tc.want)
			}
			if tc.want != nil {
				if len(pl.Output()) != 0 {
					t.Fatal("misrouted output")
				}
				return
			}
			if pl.State() != pipeline.StateCompleted || len(pl.Output()) != 1 || string((<-pl.Output()).Data) != "<S>ready</S>" {
				t.Fatal("incomplete pipeline delivery")
			}
		})
	}
}

func TestReceivePipelineInterruptedFragment(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	p.ResumeOpened()
	pl := pipeline.NewWithID(p, p.ID(), uuid.New())
	t.Cleanup(pl.Cancel)
	if err := p.AdoptPipeline(pl); err != nil {
		t.Fatal(err)
	}
	frags, err := fragments.NewFragmenter(40).Fragment(make([]byte, 100))
	if err != nil {
		t.Fatal(err)
	}
	first, err := frags[0].Encode()
	if err != nil {
		t.Fatal(err)
	}
	err = p.ReceivePipeline(t.Context(), bytes.NewReader(first), pl)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, fragments.ErrIncompleteMessage) {
		t.Fatalf("truncated stream: %v", err)
	}
}
