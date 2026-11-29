package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	pk "github.com/mj41/go-mc26/net/packet"
)

func configureNative(ctx context.Context, status *externalStatus, hash []byte) error {
	switch os.Getenv("NATIVE_LOGIN") {
	case "", "false":
		return nil
	case "true":
	default:
		return errors.New("NATIVE_LOGIN must be true or false")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	slots := make(chan struct{}, 4)
	gameplay := make(chan struct{}, 12)
	paper := nativePaperHandoff(status.backend)
	join := func(c net.Conn, in *bufio.Reader, out io.Writer, name string, id [16]byte, settings raw, skin nativeSkin) error {
		select {
		case gameplay <- struct{}{}:
			defer func() { <-gameplay }()
			if status.stats != nil {
				status.stats.activeGameplay.Add(1)
				defer status.stats.activeGameplay.Add(-1)
			}
			return paper(c, in, out, name, id, settings, skin)
		default:
			if status.stats != nil {
				status.stats.rejectedConnections.Add(1)
			}
			return nativeDisconnect(c, out, "Native gameplay is at capacity.")
		}
	}
	var mu sync.Mutex
	var start time.Time
	attempts := 0
	allow := func() bool {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if now.Sub(start) >= time.Second {
			start = now
			attempts = 0
		}
		if attempts >= 4 {
			return false
		}
		attempts++
		return true
	}
	status.native = func(c net.Conn, r *bufio.Reader, protocol int32) {
		joined := false
		if status.stats != nil {
			status.stats.pendingAuths.Add(1)
			defer func() {
				if !joined {
					status.stats.pendingAuths.Add(-1)
				}
			}()
		}
		wrappedJoin := func(c net.Conn, in *bufio.Reader, out io.Writer, name string, id [16]byte, settings raw, skin nativeSkin) error {
			if status.stats != nil && !joined {
				joined = true
				status.stats.pendingAuths.Add(-1)
			}
			return join(c, in, out, name, id, settings, skin)
		}
		if err := nativeLogin(ctx, c, r, protocol, key, hash, verifyAccount, wrappedJoin, slots, allow, status.remembered); err != nil && status.stats != nil && !joined {
			status.stats.rejectedAuths.Add(1)
		}
	}
	return nil
}

func nativePaperHandoff(address string) handoff {
	var skins nativeSkins
	return func(front net.Conn, in *bufio.Reader, out io.Writer, name string, expectedID [16]byte, settings raw, skin nativeSkin) error {
		back, err := dialNativePaper(address, name, expectedID, settings)
		if err != nil {
			_ = nativeDisconnect(front, out, "Paper is unavailable or not configured for native login.")
			return err
		}
		defer back.Conn.Close()
		if err = front.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
			return err
		}
		if err = send(out, packetid.ClientboundConfigurationClearDialog); err != nil {
			return err
		}
		if err = front.SetDeadline(time.Time{}); err != nil {
			return err
		}
		if err = back.SetDeadline(time.Time{}); err != nil {
			return err
		}
		defer skins.register(expectedID, skin)()
		done := make(chan error, 2)
		transform := nativeSkinTransform(func(id [16]byte) nativeSkin {
			if id == expectedID {
				return skin
			}
			return skins.lookup(id)
		})
		if back.threshold >= 0 {
			go func() { done <- compressNativeUpstream(back, in, back.threshold) }()
		} else {
			go func() { _, e := io.Copy(back, in); done <- e }()
		}
		go func() { done <- relayNativeDownstream(out, back.reader, back.threshold, transform) }()
		err = <-done
		_ = front.Close()
		_ = back.Close()
		<-done
		return err
	}
}

type nativePaperConn struct {
	replayConn
	threshold int
}

func dialNativePaper(address, name string, id [16]byte, settings raw) (*nativePaperConn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", address, 3*time.Second)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = conn.Close()
		}
	}()
	if err = conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		return nil, err
	}
	r := bufio.NewReader(conn)
	if err = send(conn, 0, pk.VarInt(externalProtocol), pk.String(host), pk.UnsignedShort(p), pk.VarInt(2)); err != nil {
		return nil, err
	}
	if err = send(conn, packetid.ServerboundLoginHello, pk.String(name), raw(id[:])); err != nil {
		return nil, err
	}
	packet, payload, err := readPacket(r, 4096)
	if err != nil {
		return nil, err
	}
	threshold := -1
	if packet == int(packetid.ClientboundLoginLoginCompression) {
		threshold, err = varint(payload)
		if err != nil || payload.Len() != 0 {
			return nil, badPacket
		}
		data, err := readCompressedNative(r, threshold, 4096)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(data)
		packet, err = varint(payload)
		if err != nil {
			return nil, err
		}
	}
	if packet != int(packetid.ClientboundLoginLoginFinished) {
		return nil, errors.New("expected offline Paper login success")
	}
	var got [16]byte
	if _, err = io.ReadFull(payload, got[:]); err != nil || got != id {
		return nil, errors.New("Paper offline profile mismatch")
	}
	write := func(id int32, data []byte) error { return send(conn, id, raw(data)) }
	if threshold >= 0 {
		var buf bytes.Buffer
		zw, _ := zlib.NewWriterLevel(io.Discard, zlib.BestSpeed)
		write = func(id int32, data []byte) error {
			body := append(statusAppendInt(nil, uint32(id)), data...)
			return writeCompressedNative(conn, body, threshold, zw, &buf)
		}
	}
	if err = write(int32(packetid.ServerboundLoginLoginAcknowledged), nil); err != nil {
		return nil, err
	}
	if settings != nil {
		if err = write(int32(packetid.ServerboundConfigurationClientInformation), settings); err != nil {
			return nil, err
		}
	}
	ok = true
	return &nativePaperConn{replayConn{Conn: conn, reader: r}, threshold}, nil
}
