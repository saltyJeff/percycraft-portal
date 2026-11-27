package main

import (
	"bufio"
	"errors"
	"io"
	"log"
	"net"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/data/version"
	pk "github.com/mj41/go-mc26/net/packet"
)

const (
	paperAddress = "127.0.0.1:25565"
	paperPort    = 25565
)

// paperHandoff is specific to the disposable fixture: offline mode, protocol
// 777, no compression or login plugins, and a short absolute session lifetime.
// It is not the production forwarding path.
func paperHandoff(front net.Conn, in *bufio.Reader, out io.Writer, name string, expectedID [16]byte, settings raw) error {
	const host = "127.0.0.1"
	log.Print("disposable Paper dial requested after password acceptance")
	back, err := net.DialTimeout("tcp4", paperAddress, 3*time.Second)
	if err != nil {
		return err
	}
	defer back.Close()
	_ = back.SetDeadline(time.Now().Add(8 * time.Second))
	r := bufio.NewReader(back)
	if err := send(back, 0, pk.VarInt(version.ProtocolVersion), pk.String(host), pk.UnsignedShort(paperPort), pk.VarInt(2)); err != nil {
		return err
	}
	if err := send(back, packetid.ServerboundLoginHello, pk.String(name), raw(expectedID[:])); err != nil {
		return err
	}
	id, p, err := readPacket(r, 4096)
	var profileID [16]byte
	if err != nil || id != int(packetid.ClientboundLoginLoginFinished) {
		return errors.New("fixture backend did not enter uncompressed offline login")
	}
	if _, err := io.ReadFull(p, profileID[:]); err != nil || profileID != expectedID {
		return errors.New("Paper offline profile mismatch")
	}
	if err := send(back, packetid.ServerboundLoginLoginAcknowledged); err != nil {
		return err
	}
	if settings != nil {
		if err := send(back, packetid.ServerboundConfigurationClientInformation, settings); err != nil {
			return err
		}
	}
	if err := send(out, packetid.ClientboundConfigurationClearDialog); err != nil {
		return err
	}
	// Both peers now speak configuration with identical framing and no
	// compression. The readers carry any read-ahead. Only the frontend uses
	// encryption; keep both independent cipher states alive during the splice.
	end := time.Now().Add(3 * time.Minute)
	_ = front.SetDeadline(end)
	_ = back.SetDeadline(end)
	done := make(chan error, 2)
	go func() { _, err := io.Copy(back, in); done <- err }()
	go func() { _, err := io.Copy(out, r); done <- err }()
	err = <-done
	_ = front.Close()
	_ = back.Close()
	<-done
	return err
}
