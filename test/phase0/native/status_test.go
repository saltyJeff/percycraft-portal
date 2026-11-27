package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/data/version"
	pk "github.com/mj41/go-mc26/net/packet"
)

func TestUnauthenticatedStatus(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol pk.VarInt
		status   bool
	}{
		{"server-list", version.ProtocolVersion, true},
		{"unknown-protocol", -1, true},
		{"ping-only", -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, done := openStatusProbe(t, tc.protocol)
			r := bufio.NewReader(client)
			if tc.status {
				mustSend(t, send(client, packetid.ServerboundStatusStatusRequest))
				id, response, err := readPacket(r, 512)
				if err != nil || id != int(packetid.ClientboundStatusStatusResponse) {
					t.Fatalf("expected status response, got %d: %v", id, err)
				}
				data, err := field(response, 512)
				if err != nil || response.Len() != 0 {
					t.Fatal("invalid status payload")
				}
				var status struct {
					Version struct {
						Name     string
						Protocol int
					}
					Description struct{ Text string }
					Players     json.RawMessage
				}
				if err := json.Unmarshal(data, &status); err != nil || status.Version.Name != version.Name ||
					status.Version.Protocol != version.ProtocolVersion || status.Description.Text == "" || status.Players != nil {
					t.Fatalf("unexpected public status payload: %s", data)
				}
			}
			nonce := raw{0xfe, 1, 2, 3, 4, 5, 6, 0xff}
			mustSend(t, send(client, packetid.ServerboundStatusPingRequest, nonce))
			id, pong, err := readPacket(r, 9)
			if err != nil || id != int(packetid.ClientboundStatusPongResponse) || pong.Len() != len(nonce) {
				t.Fatalf("invalid pong, got %d: %v", id, err)
			}
			echo := make([]byte, len(nonce))
			_, _ = pong.Read(echo)
			if !bytes.Equal(echo, nonce) {
				t.Fatalf("wrong pong nonce: %x", echo)
			}
			mustSend(t, <-done)
		})
	}
}

func TestMalformedStatus(t *testing.T) {
	for _, wire := range [][]byte{{2, 0, 42}, {2, 1, 42}, {10}, {1, 2}} {
		client, done := openStatusProbe(t, -1)
		_, _ = client.Write(wire)
		if err := <-done; !errors.Is(err, badPacket) {
			t.Fatalf("malformed request %x: got %v", wire, err)
		}
	}
}

func openStatusProbe(t *testing.T, protocol pk.VarInt) (net.Conn, <-chan error) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	mustSend(t, client.SetDeadline(time.Now().Add(4*time.Second)))
	busy := make(chan struct{}, 1)
	busy <- struct{}{} // Pings still work while the only login/play slot is occupied.
	done := make(chan error, 1)
	go func() {
		// Any accidental use of the nil auth dependencies would fail this test.
		done <- probe(server, nil, nil, nil, nil, busy)
	}()
	mustSend(t, send(client, 0, protocol, pk.String("localhost"), pk.UnsignedShort(25570), pk.VarInt(1)))
	return client, done
}

func mustSend(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
