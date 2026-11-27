package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

// The probe shares the disposable Paper namespace. Only the production SSH
// connection handler is under test; the legacy Java supervisor is not started.
func TestPhase0SSHForwardToPaper(t *testing.T) {
	probe := os.Getenv("PHASE0_SSH_NATIVE_PROBE")
	if probe == "" {
		t.Skip("requires the disposable Phase 0 Paper fixture")
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if c.User() != string(RolePlayer) || bcrypt.CompareHashAndPassword(hash, pass) != nil {
			return nil, errors.New("invalid fixture credentials")
		}
		return nil, nil
	}}
	config.AddHostKey(key)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(30 * time.Second)
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			err = conn.SetDeadline(deadline)
			if err == nil {
				handleSSHConnection(conn, config, "0", "127.0.0.1:25565", nil, nil, nil, nil)
			}
		}
		done <- err
	}()
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe, "-test.v", "-test.run=^TestSSHPaperJoin$")
	cmd.Env = append(os.Environ(), "PHASE0_SSH_ADDRESS="+listener.Addr().String(),
		"PHASE0_SSH_HOST_KEY="+base64.StdEncoding.EncodeToString(key.PublicKey().Marshal()))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Paper join through SSH: %v\n%s", err, output)
	}
	t.Logf("%s", output)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("SSH connection handler did not release the connection")
	}
}
