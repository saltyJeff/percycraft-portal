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
func checkTransport(parent context.Context, listener net.Listener, container string, check func(net.Conn) error) error {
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
	if err := check(client); err != nil {
		return err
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
	return nil
}

func checkLogin(client net.Conn) error {
	handshake := pk.Marshal(0, pk.VarInt(version.ProtocolVersion), pk.String("localhost"), pk.UnsignedShort(25570), pk.VarInt(2))
	if err := handshake.Pack(client, -1); err != nil {
		return err
	}
	hello := pk.Marshal(packetid.ServerboundLoginHello, pk.String("Phase0RelayCheck"), pk.UUID{})
	if err := hello.Pack(client, -1); err != nil {
		return err
	}
	_, err := readFrame(bufio.NewReader(client), pk.VarInt(packetid.ClientboundLoginHello))
	return err
}

func checkStatus(client net.Conn) error {
	handshake := pk.Marshal(0, pk.VarInt(-1), pk.String("localhost"), pk.UnsignedShort(25570), pk.VarInt(1))
	if err := handshake.Pack(client, -1); err != nil {
		return err
	}
	request := pk.Marshal(packetid.ServerboundStatusStatusRequest)
	if err := request.Pack(client, -1); err != nil {
		return err
	}
	r := bufio.NewReader(client)
	if _, err := readFrame(r, pk.VarInt(packetid.ClientboundStatusStatusResponse)); err != nil {
		return err
	}
	const nonce pk.Long = 0x1234567890abcdef
	ping := pk.Marshal(packetid.ServerboundStatusPingRequest, nonce)
	if err := ping.Pack(client, -1); err != nil {
		return err
	}
	pong, err := readFrame(r, pk.VarInt(packetid.ClientboundStatusPongResponse))
	if err != nil {
		return err
	}
	var echo pk.Long
	if _, err := echo.ReadFrom(pong); err != nil || echo != nonce || pong.Len() != 0 {
		return fmt.Errorf("expected echoed status nonce, got %x: %v", echo, err)
	}
	return nil
}

func readFrame(r *bufio.Reader, wantID pk.VarInt) (*bytes.Reader, error) {
	var size, id pk.VarInt
	if _, err := size.ReadFrom(r); err != nil || size < 2 || size > 1024 {
		return nil, fmt.Errorf("invalid native frame size %d: %v", size, err)
	}
	frame := make([]byte, int(size))
	if _, err := io.ReadFull(r, frame); err != nil {
		return nil, err
	}
	payload := bytes.NewReader(frame)
	if _, err := id.ReadFrom(payload); err != nil || id != wantID {
		return nil, fmt.Errorf("expected packet %d, got %d: %v", wantID, id, err)
	}
	return payload, nil
}
