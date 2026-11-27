package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/data/version"
	pk "github.com/mj41/go-mc26/net/packet"
)

// Check both transport directions without using a player's Minecraft account.
func checkTransport(parent context.Context, listener net.Listener, container string) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	client, err := (&net.Dialer{}).DialContext(ctx, "tcp4", listener.Addr().String())
	if err != nil {
		return err
	}
	defer client.Close()
	deadline, _ := ctx.Deadline()
	if err := client.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	incoming, err := listener.Accept()
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- bridge(ctx, incoming, container) }()
	if err := sendHello(client); err != nil {
		return err
	}
	r := bufio.NewReader(client)
	var size, id pk.VarInt
	if _, err := size.ReadFrom(r); err != nil || size < 2 || size > 1024 {
		return fmt.Errorf("invalid native login frame size %d: %v", size, err)
	}
	frame := make([]byte, int(size))
	if _, err := io.ReadFull(r, frame); err != nil {
		return err
	}
	if _, err := id.ReadFrom(bytes.NewReader(frame)); err != nil || id != pk.VarInt(packetid.ClientboundLoginHello) {
		return fmt.Errorf("expected native encryption request, got id %d: %v", id, err)
	}
	_ = client.Close()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	fmt.Println("PASS: local relay delivered a vanilla-protocol encryption request; live login not exercised")
	return nil
}

func sendHello(client net.Conn) error {
	handshake := pk.Marshal(0, pk.VarInt(version.ProtocolVersion), pk.String("localhost"), pk.UnsignedShort(25570), pk.VarInt(2))
	if err := handshake.Pack(client, -1); err != nil {
		return err
	}
	hello := pk.Marshal(packetid.ServerboundLoginHello, pk.String("Phase0RelayCheck"), pk.UUID{})
	return hello.Pack(client, -1)
}
