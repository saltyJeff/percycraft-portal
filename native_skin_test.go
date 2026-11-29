package main

import (
	"bytes"
	"testing"

	"github.com/mj41/go-mc26/data/packetid"
	pk "github.com/mj41/go-mc26/net/packet"
	"github.com/mj41/go-mc26/protocol/play"
	"github.com/mj41/go-mc26/protocol/types"
	"github.com/mj41/go-mc26/yggdrasil/user"
)

func TestNativeSkinTransformStateAndIdentity(t *testing.T) {
	alex := offlineUUID("Alex")
	steve := offlineUUID("Steve")
	other := offlineUUID("Other")
	server := offlineUUID("Server")

	encode := func(update play.PlayerInfoUpdate) []byte {
		t.Helper()
		var buf bytes.Buffer
		buf.Write(statusAppendInt(nil, uint32(packetid.ClientboundPlayPlayerInfoUpdate)))
		if _, err := update.WriteTo(&buf); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	alexSkin := nativeSkin{"alex-texture", "alex-signature"}
	steveSkin := nativeSkin{"steve-texture", "steve-signature"}
	serverSkin := nativeSkin{"server-texture", "server-signature"}
	update := play.PlayerInfoUpdate{
		Actions: types.EnumSet[types.PlayerInfoUpdateAction]{0xff},
		Entries: []play.PlayerInfoUpdateEntry{
			{ProfileID: other, Name: "Other", Listed: true, GameMode: 1, Latency: -1, ListOrder: 321, ShowHat: true,
				DisplayName: pk.Option[types.Text, *types.Text]{Has: true, Val: types.Text{Text: "Other player"}},
				ChatSession: pk.Option[types.RemoteChatSessionData, *types.RemoteChatSessionData]{Has: true}},
			{ProfileID: steve, Name: "Steve", Properties: []user.Property{{Name: "custom", Value: "value", Signature: "signature"}}},
			{ProfileID: alex, Name: "Alex"},
			{ProfileID: server, Name: "Server", Properties: []user.Property{serverSkin.property()}},
		},
	}
	original := encode(update)

	var skins nativeSkins
	leave := skins.register(alex, alexSkin)
	defer leave()
	defer skins.register(server, alexSkin)()
	alexView := nativeSkinTransform(skins.lookup)
	steveView := nativeSkinTransform(skins.lookup)
	finish := statusAppendInt(nil, uint32(packetid.ClientboundConfigurationFinishConfiguration))
	start := statusAppendInt(nil, uint32(packetid.ClientboundPlayStartConfiguration))
	if !bytes.Equal(alexView(original), original) {
		t.Fatal("rewrote a packet before play")
	}

	alexView(finish)
	update.Entries[2].Properties = []user.Property{alexSkin.property()}
	want := encode(update)
	if !bytes.Equal(alexView(original), want) {
		t.Fatal("active skin missing or other fields changed")
	}

	leaveSteve := skins.register(steve, steveSkin)
	steveView(finish)
	update.Entries[1].Properties = append(update.Entries[1].Properties, steveSkin.property())
	want = encode(update)
	for _, view := range []func([]byte) []byte{alexView, steveView} {
		if !bytes.Equal(view(original), want) {
			t.Fatal("both views should show both skins and preserve Paper's other fields")
		}
		if truncated := original[:len(original)-1]; !bytes.Equal(view(truncated), truncated) {
			t.Fatal("rewrote a truncated packet")
		}
	}
	alexView(start)
	if !bytes.Equal(alexView(original), original) || !bytes.Equal(steveView(original), want) {
		t.Fatal("configuration reentry should affect only the reentering connection")
	}
	alexView(finish)
	if !bytes.Equal(alexView(original), want) {
		t.Fatal("skins missing after configuration reentry")
	}

	leaveSteve()
	update.Entries[1].Properties = update.Entries[1].Properties[:1]
	if !bytes.Equal(alexView(original), encode(update)) {
		t.Fatal("disconnected player's skin was retained")
	}
}

func TestNativeSkinsOverlappingSessions(t *testing.T) {
	var skins nativeSkins
	id := offlineUUID("Alex")
	first := nativeSkin{"first-texture", "first-signature"}
	second := nativeSkin{"second-texture", "second-signature"}
	leaveFirst := skins.register(id, first)
	leaveSecond := skins.register(id, second)
	if got := skins.lookup(id); got != second {
		t.Fatalf("new session lookup = %v", got)
	}
	leaveFirst()
	if got := skins.lookup(id); got != second {
		t.Fatalf("old session cleanup removed the new skin: %v", got)
	}
	leaveSecond()
	if got := skins.lookup(id); got != (nativeSkin{}) {
		t.Fatalf("disconnected sessions left a skin: %v", got)
	}
}
