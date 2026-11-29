package main

import (
	"bytes"
	"io"
	"slices"
	"sync"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/nbt"
	pk "github.com/mj41/go-mc26/net/packet"
	"github.com/mj41/go-mc26/protocol/types"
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

type nativeSkins struct {
	mu     sync.RWMutex
	active map[[16]byte][]*nativeSkin
}

func (s *nativeSkins) register(id [16]byte, skin nativeSkin) func() {
	s.mu.Lock()
	if s.active == nil {
		s.active = make(map[[16]byte][]*nativeSkin)
	}
	s.active[id] = append(s.active[id], &skin)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		entries := slices.DeleteFunc(s.active[id], func(entry *nativeSkin) bool { return entry == &skin })
		if len(entries) == 0 {
			delete(s.active, id)
		} else {
			s.active[id] = entries
		}
	}
}

func (s *nativeSkins) lookup(id [16]byte) nativeSkin {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries := s.active[id]
	if len(entries) == 0 {
		return nativeSkin{}
	}
	return *entries[len(entries)-1]
}

func nativeSkinTransform(lookup func([16]byte) nativeSkin) func([]byte) []byte {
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
		return addNativeSkins(data, r, lookup)
	}
}

func addNativeSkins(data []byte, r *bytes.Reader, lookup func([16]byte) nativeSkin) []byte {
	bits, err := r.ReadByte()
	if err != nil || bits&1 == 0 {
		return data
	}
	count, err := varint(r)
	if err != nil || count > r.Len()/18 { // UUID and at least two length prefixes
		return data
	}

	var out bytes.Buffer
	copied := 0
	for range count {
		var id [16]byte
		if _, err := io.ReadFull(r, id[:]); err != nil {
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
		properties := len(data) - r.Len()
		hasTextures := false
		for range n {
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
			hasTextures = hasTextures || string(name) == "textures"
		}
		end := len(data) - r.Len()
		if err := skipNativePlayerInfoActions(r, bits); err != nil {
			return data
		}
		if hasTextures || n == 16 {
			continue
		}
		skin := lookup(id)
		if skin.Signature == "" {
			continue
		}
		out.Write(data[copied:start])
		_, _ = pk.VarInt(n + 1).WriteTo(&out)
		out.Write(data[properties:end])
		_, _ = skin.property().WriteTo(&out)
		copied = end
		if out.Len()+len(data)-copied > nativeFrameLimit {
			return data
		}
	}
	if copied == 0 || r.Len() != 0 {
		return data
	}
	out.Write(data[copied:])
	return out.Bytes()
}

// Walk the remaining fields of one entry in action order. The relay copies
// their original bytes, including display names and chat session metadata.
func skipNativePlayerInfoActions(r *bytes.Reader, bits byte) error {
	for action := types.PlayerInfoUpdateActionInitializeChat; action <= types.PlayerInfoUpdateActionUpdateHat; action++ {
		if bits&(1<<action) == 0 {
			continue
		}
		switch action {
		case types.PlayerInfoUpdateActionInitializeChat, types.PlayerInfoUpdateActionUpdateDisplayName:
			present, err := r.ReadByte()
			if err != nil || present > 1 {
				return badPacket
			}
			if present == 0 {
				continue
			}
			if action == types.PlayerInfoUpdateActionUpdateDisplayName {
				d := nbt.NewDecoder(r)
				d.NetworkFormat(true)
				if _, err := d.Decode(&nbt.RawMessage{}); err != nil {
					return err
				}
				continue
			}
			var session [24]byte // session UUID and key expiration timestamp
			if _, err := io.ReadFull(r, session[:]); err != nil {
				return err
			}
			for _, max := range [...]int{512, 4096} {
				if _, err := field(r, max); err != nil {
					return err
				}
			}
		case types.PlayerInfoUpdateActionUpdateGameMode, types.PlayerInfoUpdateActionUpdateLatency, types.PlayerInfoUpdateActionUpdateListOrder:
			if _, err := signedVarint(r); err != nil {
				return err
			}
		case types.PlayerInfoUpdateActionUpdateListed, types.PlayerInfoUpdateActionUpdateHat:
			if value, err := r.ReadByte(); err != nil || value > 1 {
				return badPacket
			}
		}
	}
	return nil
}
