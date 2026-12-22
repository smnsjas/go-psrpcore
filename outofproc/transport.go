package outofproc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Stream represents the data stream type in OutOfProcess protocol.
type Stream string

const (
	// StreamDefault is the default data stream.
	StreamDefault Stream = "Default"
	// StreamPromptResponse is used for host prompt responses.
	StreamPromptResponse Stream = "PromptResponse"
)

// NullGUID is the zero GUID used for runspace-level operations.
// Pipeline-specific operations use the pipeline's GUID.
var NullGUID = uuid.UUID{}

// PacketType represents the type of OutOfProcess packet.
type PacketType string

const (
	// PacketTypeData represents a data packet containing a PSRP fragment.
	PacketTypeData PacketType = "Data"
	// PacketTypeDataAck represents an acknowledgment for a data packet.
	PacketTypeDataAck PacketType = "DataAck"
	// PacketTypeCommand represents a command packet (pipeline creation).
	PacketTypeCommand PacketType = "Command"
	// PacketTypeCommandAck represents an acknowledgment for a command packet.
	PacketTypeCommandAck PacketType = "CommandAck"
	// PacketTypeClose represents a close signal.
	PacketTypeClose PacketType = "Close"
	// PacketTypeCloseAck represents an acknowledgment for a close signal.
	PacketTypeCloseAck PacketType = "CloseAck"
	// PacketTypeSignal represents a signal (e.g., stop).
	PacketTypeSignal PacketType = "Signal"
	// PacketTypeSignalAck represents an acknowledgment for a signal.
	PacketTypeSignalAck PacketType = "SignalAck"
)

// Packet represents a received packet from the OutOfProcess protocol.
type Packet struct {
	Type   PacketType
	PSGuid uuid.UUID
	Stream Stream
	Data   []byte // Decoded fragment data (only for Data packets)
}

const maxPacketLineBytes = 1 << 20

var (
	// ErrPacketTooLarge indicates that a packet exceeded the framing limit.
	ErrPacketTooLarge = errors.New("out-of-process packet exceeds 1 MiB")
	// ErrInvalidPacket indicates malformed or unexpected transport framing.
	ErrInvalidPacket = errors.New("invalid out-of-process packet")
	// ErrPeerDiagnostic indicates a transport error reported by the PowerShell peer.
	ErrPeerDiagnostic = errors.New("PowerShell peer reported a transport error")
)

// Transport implements newline-delimited OutOfProcess packet framing.
// ReceivePacket is intended for a single consumer. Sends are serialized.
type Transport struct {
	reader        *bufio.Reader
	writer        io.Writer
	interruptRead func() error

	writeOnce sync.Once
	writeGate chan struct{}
	writeErr  error
}

// NewTransport creates a transport that borrows its reader and writer.
// Adapter cancellation does not close or interrupt a borrowed reader.
func NewTransport(reader io.Reader, writer io.Writer) *Transport {
	return NewTransportWithReadInterrupt(reader, writer, nil)
}

// NewTransportWithReadInterrupt creates a transport whose interrupt function
// unblocks a concurrent read. An adapter invokes it at most once on cancellation
// or Close. For a borrowed connection, the function may set a read deadline
// instead of closing the connection.
func NewTransportWithReadInterrupt(reader io.Reader, writer io.Writer, interrupt func() error) *Transport {
	return &Transport{
		reader:        bufio.NewReader(reader),
		writer:        writer,
		interruptRead: interrupt,
	}
}

// NewTransportWithOwnedReader transfers ownership of reader to the adapter,
// which closes it during cancellation or Close. The writer remains borrowed.
// The reader's Close must be safe concurrently with Read and interrupt it.
func NewTransportWithOwnedReader(reader io.ReadCloser, writer io.Writer) *Transport {
	return NewTransportWithReadInterrupt(reader, writer, reader.Close)
}

// NewTransportFromReadWriter creates a transport that borrows both directions
// of the provided stream.
func NewTransportFromReadWriter(rw io.ReadWriter) *Transport {
	return NewTransport(rw, rw)
}

// sendBufferPool recycles buffers for sending packets to reduce allocations.
var sendBufferPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// SendData sends one or more complete PSRP fragments to the remote end.
func (t *Transport) SendData(psGUID uuid.UUID, data []byte) error {
	return t.SendDataWithStream(psGUID, StreamDefault, data)
}

// SendDataWithStream sends fragment data with a specific stream type.
func (t *Transport) SendDataWithStream(psGUID uuid.UUID, stream Stream, data []byte) error {
	return t.sendData(context.Background(), psGUID, stream, data)
}

func (t *Transport) sendData(ctx context.Context, id uuid.UUID, stream Stream, data []byte) error {
	if stream != StreamDefault && stream != StreamPromptResponse {
		return fmt.Errorf("%w: invalid stream", ErrInvalidPacket)
	}
	if len(data) == 0 {
		return fmt.Errorf("%w: missing data", ErrInvalidPacket)
	}
	buf := sendBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer sendBufferPool.Put(buf)

	buf.WriteString("<Data Stream='")
	buf.WriteString(string(stream))
	buf.WriteString("' PSGuid='")
	buf.WriteString(formatGUID(id))
	buf.WriteString("'>")
	const closeTag = "</Data>\n"
	maxEncodedBytes := maxPacketLineBytes - buf.Len() - len(closeTag)
	if len(data) > maxEncodedBytes || base64.StdEncoding.EncodedLen(len(data)) > maxEncodedBytes {
		return ErrPacketTooLarge
	}
	buf.Grow(base64.StdEncoding.EncodedLen(len(data)) + len(closeTag))
	encoded := buf.AvailableBuffer()
	encoded = base64.StdEncoding.AppendEncode(encoded, data)
	buf.Write(encoded)
	buf.WriteString(closeTag)
	return t.writePacket(ctx, buf.Bytes())
}

// SendCommand signals pipeline creation to the server.
func (t *Transport) SendCommand(id uuid.UUID) error {
	return t.sendControl(context.Background(), PacketTypeCommand, id)
}

// SendClose sends a close request. Use NullGUID to close the session.
func (t *Transport) SendClose(id uuid.UUID) error {
	return t.sendControl(context.Background(), PacketTypeClose, id)
}

// SendSignal sends a stop request to a pipeline.
func (t *Transport) SendSignal(id uuid.UUID) error {
	return t.sendControl(context.Background(), PacketTypeSignal, id)
}

// SendDataAck acknowledges client data from the server side.
func (t *Transport) SendDataAck(id uuid.UUID) error {
	return t.sendControl(context.Background(), PacketTypeDataAck, id)
}

// SendCloseAck acknowledges a client close request from the server side.
func (t *Transport) SendCloseAck(id uuid.UUID) error {
	return t.sendControl(context.Background(), PacketTypeCloseAck, id)
}

// SendSignalAck acknowledges a client stop request from the server side.
func (t *Transport) SendSignalAck(id uuid.UUID) error {
	return t.sendControl(context.Background(), PacketTypeSignalAck, id)
}

func (t *Transport) sendControl(ctx context.Context, typ PacketType, id uuid.UUID) error {
	packet := "<" + string(typ) + " PSGuid='" + formatGUID(id) + "' />\n"
	return t.writePacket(ctx, []byte(packet))
}

func (t *Transport) writePacket(ctx context.Context, packet []byte) error {
	t.writeOnce.Do(func() { t.writeGate = make(chan struct{}, 1) })
	select {
	case t.writeGate <- struct{}{}:
		defer func() { <-t.writeGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.writeErr != nil {
		return t.writeErr
	}

	// Deadline-capable streams can also interrupt a write already underway.
	if ctx.Done() != nil {
		if writer, ok := t.writer.(interface{ SetWriteDeadline(time.Time) error }); ok {
			deadline, _ := ctx.Deadline()
			if writer.SetWriteDeadline(deadline) == nil {
				interrupted := make(chan struct{})
				stop := context.AfterFunc(ctx, func() {
					_ = writer.SetWriteDeadline(time.Now())
					close(interrupted)
				})
				defer func() {
					if !stop() {
						<-interrupted
					}
					_ = writer.SetWriteDeadline(time.Time{})
				}()
			}
		}
	}

	n, err := t.writer.Write(packet)
	if err == nil && n == len(packet) {
		return nil
	}
	if err == nil {
		err = io.ErrShortWrite
	}
	if n != 0 {
		// Bytes already sent may leave the peer between packet boundaries,
		// or cause an acknowledgement after this write reports failure.
		t.writeErr = err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// ReceivePacket reads the next newline-terminated packet. A malformed or
// oversized line terminates the packet stream.
func (t *Transport) ReceivePacket() (*Packet, error) {
	for {
		line, err := t.readPacketLine()
		if err != nil {
			return nil, err
		}

		line = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(line), []byte("\xEF\xBB\xBF")))
		if len(line) == 0 {
			continue
		}
		switch {
		case bytes.HasPrefix(line, []byte("__NamedPipeError__")):
			return nil, fmt.Errorf("%w: named pipe", ErrPeerDiagnostic)
		case bytes.HasPrefix(line, []byte("__HyperVSocketError__")):
			return nil, fmt.Errorf("%w: Hyper-V socket", ErrPeerDiagnostic)
		case line[0] != '<':
			return nil, fmt.Errorf("%w: expected an XML packet", ErrInvalidPacket)
		default:
			return parsePacket(line, true)
		}
	}
}

func (t *Transport) readPacketLine() ([]byte, error) {
	var line []byte
	for {
		part, err := t.reader.ReadSlice('\n')
		if len(line)+len(part) > maxPacketLineBytes {
			return nil, ErrPacketTooLarge
		}
		switch {
		case err == nil && len(line) == 0:
			return part, nil
		case err == nil:
			return append(line, part...), nil
		case errors.Is(err, bufio.ErrBufferFull):
			line = append(line, part...)
		case errors.Is(err, io.EOF) && (len(line) != 0 || len(part) != 0):
			return nil, fmt.Errorf("%w: missing packet newline", ErrInvalidPacket)
		default:
			return nil, err
		}
	}
}

func parsePacket(line []byte, fastData bool) (*Packet, error) {
	if len(line) > maxPacketLineBytes {
		return nil, ErrPacketTooLarge
	}
	d := xml.NewDecoder(bytes.NewReader(line))
	token, err := d.Token()
	start, ok := token.(xml.StartElement)
	if err != nil || !ok || start.Name.Space != "" {
		return nil, fmt.Errorf("%w: expected packet element", ErrInvalidPacket)
	}
	packet, err := parsePacketHeader(start)
	if err != nil {
		return nil, err
	}
	if fastData && packet.Type == PacketTypeData {
		body, ok := plainDataBody(line, int(d.InputOffset()))
		if ok {
			packet.Data, err = decodePacketData(body)
			if err != nil {
				return nil, err
			}
			return packet, nil
		}
	}
	if err := parsePacketBody(d, start.Name, packet); err != nil {
		return nil, err
	}
	return packet, nil
}

// The header has already passed XML validation. For an ordinary Data element,
// base64 decoding validates every byte up to the exact closing tag. Alternate
// XML forms and entity references use the full token parser.
func plainDataBody(line []byte, headerEnd int) ([]byte, bool) {
	const endTag = "</Data>"
	end := len(line) - len(endTag)
	if headerEnd > end || line[headerEnd-2] == '/' || !bytes.HasSuffix(line, []byte(endTag)) {
		return nil, false
	}
	body := line[headerEnd:end]
	return body, bytes.IndexByte(body, '&') < 0
}

func decodePacketData(body []byte) ([]byte, error) {
	data := make([]byte, base64.StdEncoding.DecodedLen(len(body)))
	n, err := base64.StdEncoding.Decode(data, body)
	if err != nil || n == 0 {
		return nil, fmt.Errorf("%w: invalid base64 packet data", ErrInvalidPacket)
	}
	return data[:n], nil
}

func parsePacketBody(d *xml.Decoder, name xml.Name, packet *Packet) error {
	token, err := d.Token()
	if packet.Type == PacketTypeData {
		body, ok := token.(xml.CharData)
		if err != nil || !ok || len(body) == 0 {
			return fmt.Errorf("%w: expected packet data", ErrInvalidPacket)
		}
		packet.Data, err = decodePacketData(body)
		if err != nil {
			return err
		}
		token, err = d.Token()
	}
	if end, ok := token.(xml.EndElement); err != nil || !ok || end.Name != name {
		return fmt.Errorf("%w: expected packet end", ErrInvalidPacket)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing content", ErrInvalidPacket)
	}
	return nil
}

func parsePacketHeader(start xml.StartElement) (*Packet, error) {
	packet := &Packet{Type: PacketType(start.Name.Local), Stream: StreamDefault}
	switch packet.Type {
	case PacketTypeData, PacketTypeDataAck, PacketTypeCommand, PacketTypeCommandAck,
		PacketTypeClose, PacketTypeCloseAck, PacketTypeSignal, PacketTypeSignalAck:
	default:
		return nil, fmt.Errorf("%w: unknown packet type", ErrInvalidPacket)
	}

	var haveGUID, haveStream bool
	for _, attr := range start.Attr {
		switch {
		case attr.Name == (xml.Name{Local: "PSGuid"}) && !haveGUID:
			id, err := uuid.Parse(attr.Value)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid PSGuid attribute", ErrInvalidPacket)
			}
			packet.PSGuid, haveGUID = id, true
		case attr.Name == (xml.Name{Local: "Stream"}) && !haveStream && packet.Type == PacketTypeData:
			switch {
			case strings.EqualFold(attr.Value, string(StreamDefault)):
				packet.Stream = StreamDefault
			case strings.EqualFold(attr.Value, string(StreamPromptResponse)):
				packet.Stream = StreamPromptResponse
			default:
				return nil, fmt.Errorf("%w: invalid Stream attribute", ErrInvalidPacket)
			}
			haveStream = true
		default:
			return nil, fmt.Errorf("%w: unexpected packet attribute", ErrInvalidPacket)
		}
	}
	if !haveGUID || (packet.Type == PacketTypeData && !haveStream) {
		return nil, fmt.Errorf("%w: missing required packet attribute", ErrInvalidPacket)
	}
	return packet, nil
}

// formatGUID formats a UUID in the PowerShell-expected format (lowercase with hyphens).
func formatGUID(id uuid.UUID) string {
	return id.String()
}

// IsSessionGUID reports whether id is the session-level GUID.
func IsSessionGUID(id uuid.UUID) bool {
	return id == NullGUID
}
