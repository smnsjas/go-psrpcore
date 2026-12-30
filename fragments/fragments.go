// Package fragments handles PSRP message fragmentation and reassembly.
//
// PSRP messages can be larger than the transport's maximum message size,
// so they must be fragmented for transmission and reassembled on receipt.
//
// # Fragment Structure
//
// Each fragment has the following structure:
//
//	┌─────────────────────────────────────────────────────────┐
//	│  ObjectId (8 bytes) - Identifies the original message  │
//	├─────────────────────────────────────────────────────────┤
//	│  FragmentId (8 bytes) - Sequence number                │
//	├─────────────────────────────────────────────────────────┤
//	│  Flags (1 byte)                                        │
//	│    Bit 0: Start fragment                               │
//	│    Bit 1: End fragment                                 │
//	├─────────────────────────────────────────────────────────┤
//	│  BlobLength (4 bytes) - Length of blob data            │
//	├─────────────────────────────────────────────────────────┤
//	│  Blob (variable) - Fragment payload                    │
//	└─────────────────────────────────────────────────────────┘
//
// # Byte Order (Endianness)
//
// ALL multi-byte integer fields in fragment headers use BIG-ENDIAN (network byte order).
// This is explicitly specified in MS-PSRP Section 2.2.4:
//
//	"ObjectId, FragmentId, and BlobLength are in network-byte order (big-endian)"
//
// IMPORTANT: This differs from PSRP message headers, which use little-endian.
// The endianness difference exists because:
//   - Fragments are the transport layer (network-facing)
//   - Messages are the application layer (.NET/Windows-facing)
//
// Reference: MS-PSRP Section 2.2.4 - "Fragmentation Protocol"
//
// # Usage
//
// To fragment a message:
//
//	fragmenter := fragments.NewFragmenter(maxSize)
//	frags, err := fragmenter.Fragment(message)
//
// To reassemble fragments:
//
//	assembler := fragments.NewAssembler()
//	for _, frag := range receivedFragments {
//	    complete, message, err := assembler.Add(frag)
//	    if complete {
//	        // message is ready
//	    }
//	}
//
// # Reference
//
// MS-PSRP Section 2.2.4: https://docs.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/
package fragments

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"
)

// HeaderSize is the fragment header size in bytes.
const HeaderSize = 21

// MaxBlobSize is the maximum fragment payload size permitted by MS-PSRP.
const MaxBlobSize = 32768

// Flag bits for fragment headers.
// MS-PSRP Section 2.2.4 defines only two flags: Start (S) and End (E).
const (
	FlagStart = 1 << 0
	FlagEnd   = 1 << 1
)

var (
	// ErrInvalidFragment is returned when a fragment is malformed.
	ErrInvalidFragment = errors.New("invalid fragment")
	// ErrIncompleteMessage is returned when reassembly is incomplete.
	ErrIncompleteMessage = errors.New("incomplete message")
	// ErrDuplicateFragment is returned when a duplicate fragment is received.
	ErrDuplicateFragment = errors.New("duplicate fragment")
)

// Fragment represents a single PSRP message fragment.
type Fragment struct {
	ObjectID   uint64
	FragmentID uint64
	Start      bool
	End        bool
	Data       []byte
	buffer     *[]byte
}

// Encode serializes the fragment to bytes.
// All multi-byte fields use big-endian per MS-PSRP Section 2.2.4.
func (f *Fragment) Encode() ([]byte, error) {
	if !f.validSequence() {
		return nil, ErrInvalidFragment
	}
	if len(f.Data) > MaxBlobSize {
		return nil, fmt.Errorf("%w: fragment data too large: %d bytes exceeds maximum of %d",
			ErrInvalidFragment, len(f.Data), MaxBlobSize)
	}

	buf := make([]byte, HeaderSize+len(f.Data))

	// ObjectID (8 bytes, big-endian) - MS-PSRP 2.2.4
	binary.BigEndian.PutUint64(buf[0:8], f.ObjectID)
	// FragmentID (8 bytes, big-endian) - MS-PSRP 2.2.4
	binary.BigEndian.PutUint64(buf[8:16], f.FragmentID)

	var flags byte
	if f.Start {
		flags |= FlagStart
	}
	if f.End {
		flags |= FlagEnd
	}

	buf[16] = flags

	// BlobLength (4 bytes, big-endian) - MS-PSRP 2.2.4
	binary.BigEndian.PutUint32(buf[17:21], uint32(len(f.Data))) // #nosec G115 -- length checked above
	copy(buf[21:], f.Data)

	return buf, nil
}

// fragmentDataPool reuses buffers up to MaxBlobSize.
var fragmentDataPool = sync.Pool{
	New: func() any {
		buffer := make([]byte, 0, 4096)
		return &buffer
	},
}

// Decode deserializes a fragment from bytes.
// All multi-byte fields use big-endian per MS-PSRP Section 2.2.4.
func Decode(data []byte) (*Fragment, error) {
	if len(data) < HeaderSize {
		return nil, ErrInvalidFragment
	}
	f, size, err := decodeHeader(data[:HeaderSize])
	if err != nil {
		return nil, err
	}
	if len(data)-HeaderSize < size {
		return nil, ErrInvalidFragment
	}
	f.allocateBuffer(size)
	copy(f.Data, data[HeaderSize:HeaderSize+size])
	return f, nil
}

// Read reads one fragment from a stream. EOF means the stream ended before the
// next fragment. UnexpectedEOF means it ended during the fragment.
func Read(r io.Reader) (*Fragment, error) {
	var header [HeaderSize]byte
	if n, err := io.ReadFull(r, header[:]); err != nil {
		if n > 0 && !errors.Is(err, io.ErrUnexpectedEOF) {
			err = errors.Join(io.ErrUnexpectedEOF, err)
		}
		return nil, fmt.Errorf("read fragment header: %w", err)
	}
	f, size, err := decodeHeader(header[:])
	if err != nil {
		return nil, err
	}
	f.allocateBuffer(size)
	if _, err := io.ReadFull(r, f.Data); err != nil {
		f.Release()
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			err = errors.Join(io.ErrUnexpectedEOF, err)
		}
		return nil, fmt.Errorf("read fragment data: %w", err)
	}
	return f, nil
}

func decodeHeader(header []byte) (*Fragment, int, error) {
	size := binary.BigEndian.Uint32(header[17:21])
	if size > MaxBlobSize {
		return nil, 0, fmt.Errorf("%w: blob length %d exceeds maximum of %d", ErrInvalidFragment, size, MaxBlobSize)
	}
	flags := header[16]
	return &Fragment{
		ObjectID:   binary.BigEndian.Uint64(header[0:8]),
		FragmentID: binary.BigEndian.Uint64(header[8:16]),
		Start:      flags&FlagStart != 0,
		End:        flags&FlagEnd != 0,
	}, int(size), nil
}

func (f *Fragment) allocateBuffer(size int) {
	f.buffer = fragmentDataPool.Get().(*[]byte)
	if cap(*f.buffer) < size {
		*f.buffer = make([]byte, size)
	}
	f.Data = (*f.buffer)[:size]
}

// Release returns a buffer acquired by Decode or Read to the pool.
func (f *Fragment) Release() {
	if f.buffer != nil {
		fragmentDataPool.Put(f.buffer)
		f.buffer = nil
	}
	f.Data = nil
}

// Fragmenter splits messages into fragments.
type Fragmenter struct {
	maxSize  int
	objectID uint64
}

// NewFragmenter sets a maximum encoded frame size, including HeaderSize.
// Zero selects the protocol maximum. Fragment rejects impossible limits.
func NewFragmenter(maxSize int) *Fragmenter { return NewFragmenterWithID(maxSize, 0) }

// NewFragmenterWithID starts the sequence after currentObjectID.
func NewFragmenterWithID(maxSize int, currentObjectID uint64) *Fragmenter {
	if maxSize == 0 {
		maxSize = HeaderSize + MaxBlobSize
	}
	return &Fragmenter{
		maxSize:  maxSize,
		objectID: currentObjectID,
	}
}

// SetObjectID sets the current object ID counter.
// The next fragment generated will use objectID + 1.
// This is useful for synchronizing sequence numbers when handshake messages
// are sent via an alternate path (e.g., WSMan creationXml).
func (f *Fragmenter) SetObjectID(id uint64) {
	f.objectID = id
}

// Fragment splits data into one or more fragments.
func (f *Fragmenter) Fragment(data []byte) ([]*Fragment, error) {
	if f.maxSize < HeaderSize || (f.maxSize == HeaderSize && len(data) != 0) {
		return nil, fmt.Errorf("%w: frame limit %d cannot accommodate payload", ErrInvalidFragment, f.maxSize)
	}
	if f.objectID == math.MaxUint64 {
		return nil, errors.New("fragment object ID exhausted")
	}
	f.objectID++
	objectID := f.objectID

	maxPayload := min(f.maxSize-HeaderSize, MaxBlobSize)
	numFragments := 1
	if len(data) > 0 {
		numFragments += (len(data) - 1) / maxPayload
	}

	fragments := make([]*Fragment, 0, numFragments)
	var fragmentID uint64

	for offset := 0; offset < len(data); {
		end := offset + maxPayload
		if end > len(data) {
			end = len(data)
		}

		frag := &Fragment{
			ObjectID:   objectID,
			FragmentID: fragmentID,
			Start:      offset == 0,
			End:        end == len(data),
			Data:       data[offset:end],
		}

		fragments = append(fragments, frag)
		offset = end
		fragmentID++
	}

	// Handle empty data
	if len(fragments) == 0 {
		fragments = append(fragments, &Fragment{
			ObjectID:   objectID,
			FragmentID: 0,
			Start:      true,
			End:        true,
			Data:       nil,
		})
	}

	return fragments, nil
}

// ObjectID returns the last assigned object ID.
func (f *Fragmenter) ObjectID() uint64 { return f.objectID }

// Assembler reassembles fragments into complete messages. A reader owns its
// assembler and calls Add sequentially.
type Assembler struct {
	pending            map[uint64]*pendingMessage
	maxPendingMessages int
	maxFragmentsPerMsg int
	maxBytes           int
	pendingBytes       int
	ordered            bool
}

type pendingMessage struct {
	fragments    map[uint64][]byte
	total        uint64
	lastReceived uint64
	bytes        int
}

const (
	// DefaultMaxPendingMessages limits the number of unfinished objects.
	DefaultMaxPendingMessages = 1000
	// DefaultMaxFragmentsPerMsg limits fragment metadata for an object.
	DefaultMaxFragmentsPerMsg = 10000
	// DefaultMaxReassembledBytes bounds assembled and pending payload bytes per reader.
	DefaultMaxReassembledBytes = 64 << 20
)

// NewAssembler creates an Assembler that can accept out-of-order fragments.
func NewAssembler() *Assembler {
	return NewAssemblerWithLimits(DefaultMaxPendingMessages, DefaultMaxFragmentsPerMsg)
}

// NewAssemblerWithLimits creates an Assembler with custom object and fragment counts.
func NewAssemblerWithLimits(maxPending, maxFragments int) *Assembler {
	return &Assembler{
		pending:            make(map[uint64]*pendingMessage),
		maxPendingMessages: maxPending,
		maxFragmentsPerMsg: maxFragments,
		maxBytes:           DefaultMaxReassembledBytes,
	}
}

// NewOrderedAssembler creates an assembler for an ordered transport. It permits
// interleaved objects and requires sequential fragment IDs within each object.
// A nonpositive maxBytes selects DefaultMaxReassembledBytes.
func NewOrderedAssembler(maxBytes int) *Assembler {
	a := NewAssembler()
	a.ordered = true
	if maxBytes > 0 {
		a.maxBytes = maxBytes
	}
	return a
}

// Pending reports how many objects still need fragments.
func (a *Assembler) Pending() int { return len(a.pending) }

// Add adds a fragment and returns the assembled data when it becomes complete.
// The caller may release or reuse the fragment buffer as soon as Add returns.
func (a *Assembler) Add(f *Fragment) (complete bool, data []byte, err error) {
	if f == nil {
		return false, nil, ErrInvalidFragment
	}
	pm := a.pending[f.ObjectID]
	if err := a.validateFragment(f, pm); err != nil {
		return false, nil, err
	}
	// The common case needs no pending map entry or intermediate copy.
	if f.Start && f.End {
		if pm != nil {
			return false, nil, ErrInvalidFragment
		}
		return true, slices.Clone(f.Data), nil
	}
	if pm == nil {
		if len(a.pending) >= a.maxPendingMessages {
			return false, nil, fmt.Errorf("too many pending messages: %d >= %d", len(a.pending), a.maxPendingMessages)
		}
		pm = &pendingMessage{fragments: make(map[uint64][]byte)}
		a.pending[f.ObjectID] = pm
	}
	if !pm.accepts(f) {
		return false, nil, fmt.Errorf("%w: invalid ending for object %d", ErrInvalidFragment, f.ObjectID)
	}
	pm.fragments[f.FragmentID] = slices.Clone(f.Data)
	pm.lastReceived = max(pm.lastReceived, f.FragmentID)
	pm.bytes += len(f.Data)
	a.pendingBytes += len(f.Data)
	if f.End {
		pm.total = f.FragmentID + 1
	}
	if pm.total == 0 || uint64(len(pm.fragments)) != pm.total {
		return false, nil, nil
	}
	result := make([]byte, 0, pm.bytes)
	for id := uint64(0); id < pm.total; id++ {
		result = append(result, pm.fragments[id]...)
	}
	delete(a.pending, f.ObjectID)
	a.pendingBytes -= pm.bytes
	return true, result, nil
}

// MS-PSRP 2.2.4 numbers objects from one and fragments from zero.
func (f *Fragment) validSequence() bool {
	return f.ObjectID != 0 && f.Start == (f.FragmentID == 0)
}

// validateFragment checks sequence numbers and aggregate limits before any allocation.
func (a *Assembler) validateFragment(f *Fragment, pm *pendingMessage) error {
	if !f.validSequence() || len(f.Data) > MaxBlobSize {
		return ErrInvalidFragment
	}

	if pm != nil {
		if _, dup := pm.fragments[f.FragmentID]; dup {
			return ErrDuplicateFragment
		}
	}
	if a.ordered && ((!f.Start && pm == nil) || (pm != nil && f.FragmentID != uint64(len(pm.fragments)))) {
		return fmt.Errorf("%w: unexpected fragment %d for object %d",
			ErrInvalidFragment, f.FragmentID, f.ObjectID)
	}
	if a.maxFragmentsPerMsg <= 0 || f.FragmentID >= uint64(a.maxFragmentsPerMsg) {
		return fmt.Errorf("too many fragments for object %d", f.ObjectID)
	}
	if len(f.Data) > a.maxBytes-a.pendingBytes {
		return fmt.Errorf("%w: pending payload exceeds %d bytes", ErrInvalidFragment, a.maxBytes)
	}

	return nil
}

// An end fragment fixes the final sequence length even on unordered transports.
func (pm *pendingMessage) accepts(f *Fragment) bool {
	if pm.total != 0 {
		return !f.End && f.FragmentID < pm.total
	}
	return !f.End || f.FragmentID >= pm.lastReceived
}
