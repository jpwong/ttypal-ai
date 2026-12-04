package protocol

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	cases := []Frame{
		{Type: Hello, Payload: []byte(`{"role":"bridge"}`)},
		{Type: Data, Flags: FlagReplay, Payload: DataPayload(42, []byte("hello"))},
		{Type: Heartbeat, Payload: []byte(`{}`)},
		{Type: Bye},
	}
	for _, want := range cases {
		var buf bytes.Buffer
		if err := WriteFrame(&buf, want); err != nil {
			t.Fatalf("WriteFrame(%s): %v", want.Type, err)
		}
		got, err := ReadFrame(&buf)
		if err != nil {
			t.Fatalf("ReadFrame(%s): %v", want.Type, err)
		}
		if got.Type != want.Type || got.Flags != want.Flags || !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("round trip mismatch: got %+v want %+v", got, want)
		}
	}
}

// chunkedReader returns at most n bytes per Read to exercise partial frames.
type chunkedReader struct {
	r io.Reader
	n int
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if len(p) > c.n {
		p = p[:c.n]
	}
	return c.r.Read(p)
}

func TestReadFrameHandlesPartialReads(t *testing.T) {
	var buf bytes.Buffer
	want := Frame{Type: Data, Payload: DataPayload(7, bytes.Repeat([]byte{0xAB}, 300))}
	if err := WriteFrame(&buf, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFrame(&chunkedReader{r: &buf, n: 1})
	if err != nil {
		t.Fatalf("ReadFrame with 1-byte reads: %v", err)
	}
	if !bytes.Equal(got.Payload, want.Payload) {
		t.Fatal("payload mismatch after chunked read")
	}
}

func TestReadFrameRejectsOversize(t *testing.T) {
	hdr := []byte{byte(Data), 0, 0, 0x01, 0x00, 0x01} // 65537
	if _, err := ReadFrame(bytes.NewReader(hdr)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("want ErrFrameTooLarge, got %v", err)
	}
}

func TestWriteFrameRejectsOversize(t *testing.T) {
	f := Frame{Type: Data, Payload: make([]byte, MaxPayload+1)}
	if err := WriteFrame(io.Discard, f); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("want ErrFrameTooLarge, got %v", err)
	}
}

func TestReadFrameShortHeader(t *testing.T) {
	_, err := ReadFrame(bytes.NewReader([]byte{byte(Data), 0, 0}))
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("want io.ErrUnexpectedEOF, got %v", err)
	}
}

func TestDataPayloadRoundTrip(t *testing.T) {
	seq, data, err := ParseDataPayload(DataPayload(1<<40, []byte("abc")))
	if err != nil {
		t.Fatal(err)
	}
	if seq != 1<<40 || string(data) != "abc" {
		t.Fatalf("got seq=%d data=%q", seq, data)
	}
	if _, _, err := ParseDataPayload([]byte{1, 2, 3}); err == nil {
		t.Fatal("want error for short DATA payload")
	}
}

func TestJSONFrame(t *testing.T) {
	type hello struct {
		Protocol int    `json:"protocol"`
		Role     string `json:"role"`
	}
	f, err := NewJSONFrame(Hello, hello{Protocol: Version, Role: "bridge"})
	if err != nil {
		t.Fatal(err)
	}
	var got hello
	if err := f.DecodeJSON(&got); err != nil {
		t.Fatal(err)
	}
	if got.Protocol != Version || got.Role != "bridge" {
		t.Fatalf("unexpected decode: %+v", got)
	}
}

func TestTypeString(t *testing.T) {
	if Data.String() != "DATA" {
		t.Fatalf("Data.String() = %q", Data.String())
	}
	if got := Type(0xFE).String(); got != "TYPE(0xfe)" {
		t.Fatalf("unknown type = %q", got)
	}
}
