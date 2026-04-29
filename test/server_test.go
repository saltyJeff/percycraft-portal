package test

import (
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestSSHAuthentication(t *testing.T) {
	// Start dummy listener on 25565
	l25565, err := net.Listen("tcp", "127.0.0.1:25565")
	if err != nil {
		t.Fatalf("Failed to start dummy listener on 25565: %v", err)
	}
	defer l25565.Close()
	go func() {
		for {
			conn, err := l25565.Accept()
			if err == nil {
				conn.Close()
			} else {
				return
			}
		}
	}()

	// Start dummy listener on 8080
	l8080, err := net.Listen("tcp", "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("Failed to start dummy listener on 8080: %v", err)
	}
	defer l8080.Close()
	go func() {
		for {
			conn, err := l8080.Accept()
			if err == nil {
				conn.Close()
			} else {
				return
			}
		}
	}()

	// Test Admin Login
	adminConfig := &ssh.ClientConfig{
		User: "jeff",
		Auth: []ssh.AuthMethod{
			ssh.Password("jeff"),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}

	client, err := ssh.Dial("tcp", "localhost:2222", adminConfig)
	if err != nil {
		t.Fatalf("Failed to connect as admin: %v", err)
	}
	defer client.Close()

	// Test Admin Port Forwarding (Allowed)
	ch25565, err := client.Dial("tcp", "127.0.0.1:25565")
	if err != nil {
		t.Errorf("Admin should be allowed to port forward 25565: %v", err)
	} else {
		ch25565.Close()
	}

	// Test Admin Port Forwarding (Prohibited)
	_, err = client.Dial("tcp", "127.0.0.1:8080")
	if err == nil {
		t.Errorf("Admin should NOT be allowed to port forward 8080")
	} else if !strings.Contains(err.Error(), "prohibited") && !strings.Contains(err.Error(), "administratively prohibited") {
		t.Errorf("Expected prohibited error for admin on 8080, got: %v", err)
	}

	// Test Enroll Login
	enrollConfig := &ssh.ClientConfig{
		User: "enroll",
		Auth: []ssh.AuthMethod{
			ssh.Password("enroll"),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}

	enrollClient, err := ssh.Dial("tcp", "localhost:2222", enrollConfig)
	if err != nil {
		t.Fatalf("Failed to connect as enroll: %v", err)
	}
	defer enrollClient.Close()

	// Test Enroll Port Forwarding (Prohibited)
	_, err = enrollClient.Dial("tcp", "127.0.0.1:25565")
	if err == nil {
		t.Errorf("Enroll user should NOT be allowed to port forward 25565")
	} else if !strings.Contains(err.Error(), "prohibited") && !strings.Contains(err.Error(), "administratively prohibited") {
		t.Errorf("Expected prohibited error for enroll on 25565, got: %v", err)
	}
}
