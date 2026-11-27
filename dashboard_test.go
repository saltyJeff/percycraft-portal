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
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestDashboardSSHAuthorization(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	status := &externalStatus{current: publicStatus{}, reachable: true, expires: time.Now().Add(time.Hour)}
	status.current.Players.Online = 3
	d := newDashboard(ctx, status)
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
	player, admin, other := connect("player"), connect("admin"), connect("admin")
	if c, err := player.Dial("tcp", "localhost:8080"); err == nil {
		c.Close()
		t.Fatal("player can forward dashboard")
	}
	if c, err := admin.Dial("tcp", "example.invalid:8080"); err == nil {
		c.Close()
		t.Fatal("non-loopback dashboard target accepted")
	}
	sess, err := admin.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	in, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Shell(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(in, "dashboard\r"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(out)
	var token string
	for token == "" {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if _, v, ok := strings.Cut(line, "Token (2 minutes): "); ok {
			token = strings.TrimSpace(v)
		}
	}
	call := func(client *ssh.Client, method, path, host, origin, body string, cookie *http.Cookie, want int) (*http.Response, []byte) {
		t.Helper()
		c, err := client.Dial("tcp", "localhost:8080")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		req, err := http.NewRequest(method, "http://"+host+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Close = true
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if method == "POST" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			req.AddCookie(cookie)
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
		return response, data
	}
	form := url.Values{"token": {token}}.Encode()
	origin := "http://" + dashboardHost
	call(admin, "GET", "/api/status", dashboardHost, "", "", nil, 401)
	call(admin, "POST", "/session", dashboardHost, "http://other.invalid", form, nil, 403)
	call(admin, "GET", "/", "wrong.invalid", "", "", nil, 403)
	call(admin, "POST", "/session", dashboardHost, origin, strings.Repeat("x", 300), nil, 413)
	call(other, "POST", "/session", dashboardHost, origin, form, nil, 401)
	response, _ := call(admin, "POST", "/session", dashboardHost, origin, form, nil, 303)
	cookies := response.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("unexpected session cookie")
	}
	call(admin, "POST", "/session", dashboardHost, origin, form, nil, 401)
	call(other, "GET", "/api/status", dashboardHost, "", "", cookies[0], 401)
	_, data := call(admin, "GET", "/api/status", dashboardHost, "", "", cookies[0], 200)
	if !bytes.Contains(data, []byte(`"online":3`)) {
		t.Fatalf("unexpected status: %s", data)
	}
	admin.Close()
	call(connect("admin"), "GET", "/api/status", dashboardHost, "", "", cookies[0], 401)
}
