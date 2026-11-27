package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/data/version"
	pk "github.com/mj41/go-mc26/net/packet"
)

// Report only the gateway. This path must never dial Paper or verify an account.
var statusJSON = pk.String(fmt.Sprintf(`{"version":{"name":%q,"protocol":%d},"description":{"text":"Percycraft Phase 0 - password required to join"}}`, version.Name, version.ProtocolVersion))

func serveStatus(c net.Conn, r *bufio.Reader) error {
	if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	id, body, err := readPacket(r, 9)
	if err != nil {
		return err
	}
	if id == int(packetid.ServerboundStatusStatusRequest) {
		if body.Len() != 0 {
			return badPacket
		}
		if err := send(c, packetid.ClientboundStatusStatusResponse, statusJSON); err != nil {
			return err
		}
		id, body, err = readPacket(r, 9)
		if errors.Is(err, io.EOF) {
			return nil // Some clients only request the status JSON.
		}
		if err != nil {
			return err
		}
	}
	if id != int(packetid.ServerboundStatusPingRequest) || body.Len() != 8 {
		return badPacket
	}
	var nonce [8]byte
	if _, err := io.ReadFull(body, nonce[:]); err != nil {
		return err
	}
	return send(c, packetid.ClientboundStatusPongResponse, raw(nonce[:]))
}
