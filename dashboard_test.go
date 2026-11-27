package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestDashboardSSHAuthorization(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	status := &externalStatus{current: publicStatus{}, reachable: true, expires: time.Now().Add(time.Hour)}
	status.current.Players.Online = 3
	d := newDashboard(ctx, status, nil, nil, nil)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if string(p) == "test" && (c.User() == "admin" || c.User() == "player") {
			return nil, nil
		}
		return nil, fmt.Errorf("denied")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go handleSSHConnection(c, cfg, "0", "127.0.0.1:1", nil, nil, nil, d)
		}
	}()
	connect := func(role string) *ssh.Client {
		raw, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { raw.Close() })
		_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
		c, ch, req, err := ssh.NewClientConn(raw, l.Addr().String(), &ssh.ClientConfig{User: role, Auth: []ssh.AuthMethod{ssh.Password("test")}, HostKeyCallback: ssh.FixedHostKey(signer.PublicKey())})
		if err != nil {
			t.Fatal(err)
		}
		client := ssh.NewClient(c, ch, req)
		t.Cleanup(func() { client.Close() })
		return client
	}
	player, admin := connect("player"), connect("admin")
	if c, err := player.Dial("tcp", "localhost:8080"); err == nil {
		c.Close()
		t.Fatal("player can forward dashboard")
	}
	if c, err := admin.Dial("tcp", "example.invalid:8080"); err == nil {
		c.Close()
		t.Fatal("non-loopback dashboard target accepted")
	}
	call := func(client *ssh.Client, method, path, host, origin string, want int) []byte {
		t.Helper()
		c, err := client.Dial("tcp", "localhost:8080")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		req, err := http.NewRequest(method, "http://"+host+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Close = true
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if err := req.Write(c); err != nil {
			t.Fatal(err)
		}
		response, err := http.ReadResponse(bufio.NewReader(c), req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, response.StatusCode, want, data)
		}
		if len(response.Cookies()) != 0 {
			t.Fatal("dashboard set a cookie")
		}
		return data
	}
	call(admin, "GET", "/", dashboardHost, "http://other.invalid", 403)
	call(admin, "GET", "/", "wrong.invalid", "", 403)
	call(admin, "POST", "/session", dashboardHost, "http://"+dashboardHost, 404)
	call(admin, "GET", "/", dashboardHost, "", 200)
	call(admin, "GET", "/", dashboardLocalhost, "http://"+dashboardLocalhost, 200)
	call(admin, "GET", "/", dashboardLocalhost, "http://"+dashboardHost, 403)
	data := call(admin, "GET", "/api/status", dashboardHost, "", 200)
	if !bytes.Contains(data, []byte(`"online":3`)) {
		t.Fatalf("unexpected status: %s", data)
	}
	admin.Close()
	if c, err := admin.Dial("tcp", "localhost:8080"); err == nil {
		c.Close()
		t.Fatal("closed SSH connection can still forward")
	}
	call(connect("admin"), "GET", "/api/status", dashboardHost, "", 200)
}
