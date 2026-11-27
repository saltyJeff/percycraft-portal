package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestExternalHostKeyPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := ensureExternalHostKey(path); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureExternalHostKey(path); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("host key changed")
	}
	if _, err := ssh.ParsePrivateKey(second); err != nil {
		t.Fatal(err)
	}
}

func TestExternalConfigValidation(t *testing.T) {
	for _, addr := range []string{"bad", "localhost:http", "localhost:0", "localhost:65536", ":1234"} {
		if err := externalAddress("MC_ADDRESS", addr); err == nil {
			t.Errorf("accepted %q", addr)
		}
	}
	t.Setenv("PLAYER_PASSWORD_HASH", "not a hash")
	t.Setenv("PLAYER_PASSWORD_HASH_FILE", "")
	if _, err := externalPassword("PLAYER_PASSWORD_HASH"); err == nil {
		t.Fatal("accepted an invalid hash")
	}
}

// Invoked by the isolated Compose smoke test with its scanned host key.
func TestExternalDeployment(t *testing.T) {
	address := os.Getenv("PHASE1_SSH_ADDRESS")
	if address == "" {
		t.Skip("requires the disposable Phase 1 Compose project")
	}
	status := &externalStatus{backend: address}
	public, err := status.query()
	if err != nil || !bytes.Contains(public.Description, []byte(os.Getenv("MOTD"))) || public.Players.Online != 0 || public.Players.Max <= 0 {
		t.Fatalf("public status did not report fixture MOTD and player counts: %+v (%v)", public, err)
	}
	encoded, err := base64.StdEncoding.DecodeString(os.Getenv("PHASE1_SSH_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParsePublicKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", address, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ClientConfig{User: "player", Auth: []ssh.AuthMethod{ssh.Password("test")}, HostKeyCallback: ssh.FixedHostKey(key)}
	cc, channels, requests, err := ssh.NewClientConn(conn, address, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(cc, channels, requests)
	defer client.Close()
	for _, rejected := range []string{"localhost:8080", "localhost:25566", "example.invalid:25565"} {
		if ch, err := client.Dial("tcp", rejected); err == nil {
			ch.Close()
			t.Fatalf("unexpected forwarding to %s", rejected)
		}
	}
	ch, err := client.Dial("tcp", "localhost:25565")
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	// Minecraft 26.3 status handshake, followed by an empty status request.
	handshake := []byte{16, 0, 0x89, 6, 9, 'l', 'o', 'c', 'a', 'l', 'h', 'o', 's', 't', 0x63, 0xdd, 1, 1, 0}
	if _, err := ch.Write(handshake); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(ch)
	var size int
	for i := 0; ; i++ {
		b, err := r.ReadByte()
		if err != nil || i == 3 {
			t.Fatalf("invalid status frame: %v", err)
		}
		size |= int(b&127) << (7 * i)
		if b < 128 {
			break
		}
	}
	if size == 0 || size > 16<<10 {
		t.Fatalf("unexpected status length %d", size)
	}
	frame := make([]byte, size)
	if _, err := io.ReadFull(r, frame); err != nil || frame[0] != 0 || !bytes.Contains(frame, []byte(`"protocol":777`)) {
		t.Fatalf("expected a 26.3 status response through SSH: %v", err)
	}
}
