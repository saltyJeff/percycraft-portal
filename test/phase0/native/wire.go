package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/mj41/go-mc26/net/packet"
)

var badPacket = errors.New("invalid packet")

// Packet IDs and lengths must be nonnegative, unlike a handshake's protocol ID.
func varint(r io.ByteReader) (int, error) {
	n, err := signedVarint(r)
	if err == nil && n < 0 {
		return 0, badPacket
	}
	return int(n), err
}

func signedVarint(r io.ByteReader) (int32, error) {
	var n uint32
	for i := 0; i < 5; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if i == 4 && b > 15 {
			return 0, badPacket
		}
		n |= uint32(b&127) << (7 * i)
		if b < 128 {
			return int32(n), nil
		}
	}
	return 0, badPacket
}

func field(r *bytes.Reader, max int) ([]byte, error) {
	n, err := varint(r)
	if err != nil || n > max || n > r.Len() {
		return nil, badPacket
	}
	b := make([]byte, n)
	_, err = io.ReadFull(r, b)
	return b, err
}

func readPacket(r interface {
	io.Reader
	io.ByteReader
}, max int) (int, *bytes.Reader, error) {
	n, err := varint(r)
	if err != nil {
		return 0, nil, err
	}
	if n < 1 || n > max {
		return 0, nil, badPacket
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, nil, err
	}
	payload := bytes.NewReader(b)
	id, err := varint(payload)
	return id, payload, err
}

func send[ID ~int32 | int](w io.Writer, id ID, fields ...packet.FieldEncoder) error {
	p := packet.Marshal(id, fields...)
	return p.Pack(w, -1)
}

type raw []byte

func (v raw) WriteTo(w io.Writer) (int64, error) { n, err := w.Write(v); return int64(n), err }

// CustomClickAction payload is a length-prefixed network NBT tag. Accept only
// the exact shape produced by our own dialog: a single string in a compound.
func passwordResponse(r *bytes.Reader, action string) ([]byte, error) {
	id, err := field(r, 128)
	if err != nil || string(id) != action {
		return nil, badPacket
	}
	payload, err := field(r, 128)
	if err != nil || r.Len() != 0 {
		return nil, badPacket
	}
	prefix := []byte{10, 8, 0, 8, 'p', 'a', 's', 's', 'w', 'o', 'r', 'd'}
	if len(payload) < len(prefix)+3 || !bytes.HasPrefix(payload, prefix) {
		return nil, badPacket
	}
	payload = payload[len(prefix):]
	n := int(binary.BigEndian.Uint16(payload))
	if n < 1 || n > 72 || len(payload) != 2+n+1 || payload[2+n] != 0 {
		return nil, badPacket
	}
	value := payload[2 : 2+n]
	if !utf8.Valid(value) {
		return nil, badPacket
	}
	for _, b := range value {
		if b < 32 || b > 126 {
			return nil, badPacket
		}
	}
	return value, nil
}
