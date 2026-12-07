// Package protocol implements the ttypal remote-serial wire format.
//
// Every frame is a 6-byte header followed by a payload:
//
//	+--------+--------+----------------------------------------+
//	| type   | flags  | length (u32, big-endian)               |
//	+--------+--------+----------------------------------------+
//	| payload (length bytes)                                  |
//	+---------------------------------------------------------+
//
// Control payloads are UTF-8 JSON, DATA payloads are binary. See
// docs/remote-serial-design.md section 6 for the full contract.
package protocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	// Version is the current wire protocol version.
	Version = 1
	// HeaderSize is the fixed frame header length.
	HeaderSize = 6
	// MaxPayload is the largest payload a frame may carry.
	MaxPayload = 65536
	// FlagReplay marks DATA frames that carry replayed history.
	FlagReplay = 0x01
)

// Type identifies a frame kind.
type Type uint8

// Frame types defined by the protocol.
const (
	Hello        Type = 0x01
	HelloAck     Type = 0x02
	HelloErr     Type = 0x03
	Attach       Type = 0x10
	AttachAck    Type = 0x11
	AttachErr    Type = 0x12
	Detach       Type = 0x13
	Data         Type = 0x20
	Tx           Type = 0x21
	TxAck        Type = 0x22
	Status       Type = 0x23
	ReplayReq    Type = 0x30
	Gap          Type = 0x31
	Heartbeat    Type = 0x40
	HeartbeatAck Type = 0x41
	StreamStart  Type = 0x50
	StreamStop   Type = 0x51
	ListReq      Type = 0x60
	ListResp     Type = 0x61
	Error        Type = 0x70
	Bye          Type = 0x71
)

var typeNames = map[Type]string{
	Hello:        "HELLO",
	HelloAck:     "HELLO_ACK",
	HelloErr:     "HELLO_ERR",
	Attach:       "ATTACH",
	AttachAck:    "ATTACH_ACK",
	AttachErr:    "ATTACH_ERR",
	Detach:       "DETACH",
	Data:         "DATA",
	Tx:           "TX",
	TxAck:        "TX_ACK",
	Status:       "STATUS",
	ReplayReq:    "REPLAY_REQ",
	Gap:          "GAP",
	Heartbeat:    "HEARTBEAT",
	HeartbeatAck: "HEARTBEAT_ACK",
	StreamStart:  "STREAM_START",
	StreamStop:   "STREAM_STOP",
	ListReq:      "LIST_REQ",
	ListResp:     "LIST_RESP",
	Error:        "ERROR",
	Bye:          "BYE",
}

// String returns the protocol name of the frame type, or a hex fallback for
// unknown types so that logs never lose information.
func (t Type) String() string {
	if name, ok := typeNames[t]; ok {
		return name
	}
	return fmt.Sprintf("TYPE(0x%02x)", uint8(t))
}

// Frame is one protocol frame. Payload is nil for frames without a body.
type Frame struct {
	Type    Type
	Flags   uint8
	Payload []byte
}

// IsReplay reports whether the frame carries replayed history.
func (f Frame) IsReplay() bool { return f.Flags&FlagReplay != 0 }

// MaxFrameSize is the largest encoded frame: header plus MaxPayload.
func MaxFrameSize() int { return HeaderSize + MaxPayload }

// ErrFrameTooLarge is returned when a frame header announces a payload larger
// than MaxPayload. The connection must be closed after this error.
var ErrFrameTooLarge = errors.New("protocol: frame too large")

// ReadFrame reads exactly one frame from r. It handles partial reads, so it is
// safe to call against a TCP/TLS stream.
func ReadFrame(r io.Reader) (Frame, error) {
	return ReadFrameLimit(r, MaxPayload)
}

// ReadFrameLimit is ReadFrame with an explicit payload ceiling, so a peer
// cannot make the reader allocate more than the configured limit. Values
// outside (0, MaxPayload] fall back to MaxPayload.
func ReadFrameLimit(r io.Reader, maxPayload int) (Frame, error) {
	if maxPayload <= 0 || maxPayload > MaxPayload {
		maxPayload = MaxPayload
	}
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	length := binary.BigEndian.Uint32(hdr[2:])
	if length > uint32(maxPayload) {
		return Frame{}, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, length, maxPayload)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, err
	}
	return Frame{Type: Type(hdr[0]), Flags: hdr[1], Payload: payload}, nil
}

// WriteFrame writes one frame to w in a single call.
func WriteFrame(w io.Writer, f Frame) error {
	if len(f.Payload) > MaxPayload {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(f.Payload), MaxPayload)
	}
	buf := make([]byte, HeaderSize+len(f.Payload))
	buf[0] = byte(f.Type)
	buf[1] = f.Flags
	binary.BigEndian.PutUint32(buf[2:HeaderSize], uint32(len(f.Payload)))
	copy(buf[HeaderSize:], f.Payload)
	_, err := w.Write(buf)
	return err
}

// NewJSONFrame builds a control frame whose payload is the JSON encoding of v.
func NewJSONFrame(t Type, v any) (Frame, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return Frame{}, fmt.Errorf("protocol: encode %s: %w", t, err)
	}
	return Frame{Type: t, Payload: payload}, nil
}

// DecodeJSON decodes a control frame payload into v.
func (f Frame) DecodeJSON(v any) error {
	if err := json.Unmarshal(f.Payload, v); err != nil {
		return fmt.Errorf("protocol: decode %s: %w", f.Type, err)
	}
	return nil
}

// DataPayload encodes a DATA payload: an 8-byte big-endian sequence number
// followed by the raw bytes.
func DataPayload(seq uint64, data []byte) []byte {
	payload := make([]byte, 8+len(data))
	binary.BigEndian.PutUint64(payload[:8], seq)
	copy(payload[8:], data)
	return payload
}

// ParseDataPayload splits a DATA payload into its sequence number and bytes.
func ParseDataPayload(payload []byte) (uint64, []byte, error) {
	if len(payload) < 8 {
		return 0, nil, fmt.Errorf("protocol: DATA payload too short: %d", len(payload))
	}
	return binary.BigEndian.Uint64(payload[:8]), payload[8:], nil
}
