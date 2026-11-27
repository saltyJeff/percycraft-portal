package main

import (
	"bytes"
	"io"

	"github.com/mj41/go-mc26/data/packetid"
	pk "github.com/mj41/go-mc26/net/packet"
	"github.com/mj41/go-mc26/yggdrasil/user"
)

func (s nativeSkin) property() user.Property {
	return user.Property{Name: "textures", Value: s.Value, Signature: s.Signature}
}

func (s nativeSkin) properties() pk.FieldEncoder {
	if s.Signature == "" {
		return pk.VarInt(0)
	}
	return pk.Tuple{pk.VarInt(1), s.property()}
}

// Leave Paper's UUID, name, and other profile fields unchanged. Only decorate
// this client's own Add Player entry when Paper includes it first in the update.
func nativeSkinTransform(ownID [16]byte, skin nativeSkin) func([]byte) []byte {
	if skin.Signature == "" {
		return nil
	}
	playing := false
	return func(data []byte) []byte {
		r := bytes.NewReader(data)
		id, err := varint(r)
		if err != nil {
			return data
		}
		if !playing {
			if id == int(packetid.ClientboundConfigurationFinishConfiguration) && r.Len() == 0 {
				playing = true
			}
			return data
		}
		if id == int(packetid.ClientboundPlayStartConfiguration) && r.Len() == 0 {
			playing = false
			return data
		}
		if id != int(packetid.ClientboundPlayPlayerInfoUpdate) {
			return data
		}
		actions, err := r.ReadByte()
		if err != nil || actions&1 == 0 {
			return data
		}
		count, err := varint(r)
		if err != nil || count < 1 {
			return data
		}
		var entryID [16]byte
		if _, err := io.ReadFull(r, entryID[:]); err != nil || entryID != ownID {
			return data
		}
		if _, err := field(r, 64); err != nil {
			return data
		}
		start := len(data) - r.Len()
		n, err := varint(r)
		if err != nil || n > 16 {
			return data
		}
		parts := make([][]byte, 0, n)
		for range n {
			pos := len(data) - r.Len()
			name, err := field(r, 64)
			if err != nil {
				return data
			}
			if _, err := field(r, 8192); err != nil {
				return data
			}
			signed, err := r.ReadByte()
			if err != nil || signed > 1 {
				return data
			}
			if signed == 1 {
				if _, err := field(r, 1024); err != nil {
					return data
				}
			}
			if string(name) != "textures" {
				parts = append(parts, data[pos:len(data)-r.Len()])
			}
		}
		var out bytes.Buffer
		out.Write(data[:start])
		_, _ = pk.VarInt(len(parts) + 1).WriteTo(&out)
		for _, part := range parts {
			out.Write(part)
		}
		_, _ = skin.property().WriteTo(&out)
		out.Write(data[len(data)-r.Len():])
		if out.Len() > nativeFrameLimit {
			return data
		}
		return out.Bytes()
	}
}
