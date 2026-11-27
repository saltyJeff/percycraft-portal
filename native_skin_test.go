package main

import (
	"bytes"
	"testing"

	"github.com/mj41/go-mc26/data/packetid"
)

func TestNativeSkinTransformStateAndIdentity(t *testing.T) {
	own := [16]byte{1}
	update := func(id [16]byte) []byte {
		b := statusAppendInt(nil, uint32(packetid.ClientboundPlayPlayerInfoUpdate))
		b = append(b, 1, 1) // ADD_PLAYER, one entry
		b = append(b, id[:]...)
		return append(b, 1, 'x', 0) // name and no properties
	}
	apply := nativeSkinTransform(own, nativeSkin{"texture", "signature"})
	mine, other := update(own), update([16]byte{2})
	if !bytes.Equal(apply(mine), mine) {
		t.Fatal("rewrote a packet before play")
	}
	apply(statusAppendInt(nil, uint32(packetid.ClientboundConfigurationFinishConfiguration)))
	if !bytes.Equal(apply(other), other) {
		t.Fatal("rewrote an unrelated player's packet")
	}
	got := apply(mine)
	if !bytes.HasPrefix(got, mine[:len(mine)-1]) || !bytes.Contains(got, []byte("signature")) {
		t.Fatal("skin missing or identity modified")
	}
	apply(statusAppendInt(nil, uint32(packetid.ClientboundPlayStartConfiguration)))
	if !bytes.Equal(apply(mine), mine) {
		t.Fatal("rewrote a packet during configuration reentry")
	}
	apply(statusAppendInt(nil, uint32(packetid.ClientboundConfigurationFinishConfiguration)))
	if !bytes.Equal(apply(mine), got) {
		t.Fatal("skin not restored after configuration reentry")
	}
}
