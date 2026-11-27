package main

import (
	"bufio"
	"context"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestExternalShutdownClosesListenerAndActiveConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	entered := make(chan struct{})
	status := &externalStatus{native: func(_ net.Conn, r *bufio.Reader, _ int32) { close(entered); _, _ = r.ReadByte() }}
	done := make(chan error, 1)
	go func() { done <- serveSSHListener(ctx, l, &ssh.ServerConfig{}, "127.0.0.1:1", nil, status, nil) }()
	c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	// Login handshake for protocol 777 with a one-byte hostname.
	if err := sendStatusFrame(c, []byte{0, 0x89, 6, 1, 'x', 0x63, 0xdd, 2}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("native handler did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown did not drain the active connection")
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection remained open")
	}
	if extra, err := net.DialTimeout("tcp", l.Addr().String(), time.Second); err == nil {
		extra.Close()
		t.Fatal("listener still accepts connections")
	}
}
