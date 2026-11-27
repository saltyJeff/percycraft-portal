package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/crypto/bcrypt"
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

func testSSHServerConfig(t *testing.T) (*ssh.ServerConfig, ssh.PublicKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	playerHash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	adminHash, err := bcrypt.GenerateFromPassword([]byte("admin-test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		MaxAuthTries: 3,
		PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			switch Role(c.User()) {
			case RolePlayer:
				if bcrypt.CompareHashAndPassword(playerHash, p) == nil {
					return nil, nil
				}
			case RoleAdmin:
				if bcrypt.CompareHashAndPassword(adminHash, p) == nil {
					return nil, nil
				}
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(signer)
	return cfg, signer.PublicKey()
}

func dialRoleSSH(t *testing.T, addr string, hostKey ssh.PublicKey, role, pass string) *ssh.Client {
	t.Helper()
	raw, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	c, ch, req, err := ssh.NewClientConn(raw, addr, &ssh.ClientConfig{
		User:            role,
		Auth:            []ssh.AuthMethod{ssh.Password(pass)},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.SetDeadline(time.Time{})
	client := ssh.NewClient(c, ch, req)
	t.Cleanup(func() { client.Close() })
	return client
}

func TestExternalShutdownCancelsAllSubsystems(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Mock runner WebSocket server.
	runnerClosed := make(chan struct{})
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{runnerProtocol}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		defer close(runnerClosed)
		_ = wsjson.Write(r.Context(), ws, runnerMessage{Type: "logHistory"})
		var msg runnerMessage
		for wsjson.Read(r.Context(), ws, &msg) == nil {
		}
	}))
	defer wsServer.Close()
	runner := &runnerConsole{
		endpoint: "ws" + strings.TrimPrefix(wsServer.URL, "http"),
		origin:   wsServer.URL,
		password: "shutdown-runner-secret-0123456789abcdef",
		writes:   make(chan struct{}, 1),
	}
	runnerDone := make(chan struct{})
	go func() { defer close(runnerDone); runner.run(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, online := runner.history(0); online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("runner did not connect")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 2. Dummy backend for SSH gameplay forwarding.
	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	backendAccepted := make(chan struct{}, 1)
	backendClosed := make(chan struct{}, 1)
	go func() {
		c, err := backend.Accept()
		if err != nil {
			return
		}
		backendAccepted <- struct{}{}
		defer func() {
			c.Close()
			backendClosed <- struct{}{}
		}()
		_, _ = io.Copy(io.Discard, c)
	}()

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	stats := newPortalStats()
	status := &externalStatus{backend: backend.Addr().String(), stats: stats, expires: time.Now().Add(time.Hour)}
	status.native = func(c net.Conn, r *bufio.Reader, protocol int32) {
		stats.pendingAuths.Add(1)
		defer stats.pendingAuths.Add(-1)
		_ = nativeLogin(ctx, c, r, protocol, rsaKey, nil, func(context.Context, string, string) (verifiedProfile, error) {
			return verifiedProfile{}, loginFailure
		}, nil, nil, func() bool { return false }, nil)
	}
	dash := newDashboard(ctx, status, runner, nil, nil)
	status.dashboard = dash

	cfg, hostKey := testSSHServerConfig(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	serveDone := make(chan error, 1)
	go func() { serveDone <- serveSSHListener(ctx, l, cfg, backend.Addr().String(), runner, status, nil) }()
	addr := l.Addr().String()

	// Pending protocol detection: 1 byte 'S' stalls in detectExternal.
	pendingDetect, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pendingDetect.Close()
	_, _ = pendingDetect.Write([]byte{'S'})

	// Pending SSH authentication: banner sent, no auth attempted.
	pendingSSH, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pendingSSH.Close()
	_, _ = io.WriteString(pendingSSH, "SSH-2.0-stalled\r\n")

	// Pending native authentication: Minecraft 777 login handshake sent, then stalled.
	pendingNative, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pendingNative.Close()
	if err := sendStatusFrame(pendingNative, []byte{0, 0x89, 6, 1, 'x', 0x63, 0xdd, 2}); err != nil {
		t.Fatal(err)
	}

	// Established SSH gameplay forward.
	player := dialRoleSSH(t, addr, hostKey, "player", "test")
	fwd, err := player.Dial("tcp", "localhost:25565")
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()
	select {
	case <-backendAccepted:
	case <-time.After(time.Second):
		t.Fatal("backend did not accept player forward")
	}

	// Active dashboard SSE stream.
	admin := dialRoleSSH(t, addr, hostKey, "admin", "admin-test")
	sseConn, err := admin.Dial("tcp", "localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	defer sseConn.Close()
	req, _ := http.NewRequest("GET", "http://"+dashboardHost+"/api/console/events", nil)
	if err := req.Write(sseConn); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(sseConn), req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "event: runner") {
			break
		}
	}
	sseDone := make(chan error, 1)
	go func() {
		for scanner.Scan() {
		}
		sseDone <- scanner.Err()
	}()

	// Wait until pending detection & pending native auth counters are active.
	waitUntil := time.Now().Add(2 * time.Second)
	for (stats.pendingDetections.Load() < 1 || stats.pendingAuths.Load() < 1) && time.Now().Before(waitUntil) {
		time.Sleep(5 * time.Millisecond)
	}
	if stats.pendingDetections.Load() < 1 || stats.pendingAuths.Load() < 1 {
		t.Fatalf("expected active pending detection (%d) and native auth (%d)", stats.pendingDetections.Load(), stats.pendingAuths.Load())
	}

	// Trigger graceful shutdown.
	cancel()

	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("serveSSHListener returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serveSSHListener did not drain within 3s")
	}
	for name, ch := range map[string]chan struct{}{
		"runner.run":        runnerDone,
		"runner WebSocket":  runnerClosed,
		"forwarded backend": backendClosed,
	} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not close on shutdown", name)
		}
	}
	select {
	case <-sseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not terminate on shutdown")
	}
	runner.mu.Lock()
	watchers := len(runner.watchers)
	runner.mu.Unlock()
	if watchers != 0 || stats.pendingDetections.Load() != 0 || stats.pendingAuths.Load() != 0 || stats.activeSSH.Load() != 0 {
		t.Fatalf("resource leak after shutdown: watchers=%d detect=%d auth=%d ssh=%d",
			watchers, stats.pendingDetections.Load(), stats.pendingAuths.Load(), stats.activeSSH.Load())
	}
}

func TestExternalOverloadAndRecovery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	go func() {
		for {
			c, err := backend.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	stats := newPortalStats()
	status := &externalStatus{backend: backend.Addr().String(), stats: stats, expires: time.Now().Add(time.Hour)}
	dash := newDashboard(ctx, status, nil, nil, nil)
	status.dashboard = dash

	cfg, hostKey := testSSHServerConfig(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	serveDone := make(chan error, 1)
	go func() { serveDone <- serveSSHListener(ctx, l, cfg, backend.Addr().String(), nil, status, nil) }()
	addr := l.Addr().String()

	player := dialRoleSSH(t, addr, hostKey, "player", "test")
	fwd, err := player.Dial("tcp", "localhost:25565")
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()
	admin := dialRoleSSH(t, addr, hostKey, "admin", "admin-test")

	assertEcho := func(conn net.Conn, msg string) {
		t.Helper()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.WriteString(conn, msg); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len(msg))
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != msg {
			t.Fatalf("echo %q failed: %q (%v)", msg, buf, err)
		}
	}
	assertEcho(fwd, "baseline")

	for cycle := 0; cycle < 2; cycle++ {
		var mu sync.Mutex
		var flood []net.Conn
		var wg sync.WaitGroup
		for i := 0; i < 80; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				c, err := net.DialTimeout("tcp", addr, time.Second)
				if err != nil {
					return
				}
				switch idx % 2 {
				case 0:
					_, _ = c.Write([]byte{'S'})
				case 1:
					_, _ = io.WriteString(c, "SSH-2.0-flood\r\n")
				}
				mu.Lock()
				flood = append(flood, c)
				mu.Unlock()
			}(i)
		}
		wg.Wait()
		// Also send malformed Minecraft frames while slots are saturated.
		for i := 0; i < 10; i++ {
			if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
				_, _ = c.Write([]byte{0xff, 0xff, 0xff, 0xff, 8})
				_ = c.Close()
			}
		}

		// Established gameplay and admin sessions must remain serviceable during overload.
		assertEcho(fwd, fmt.Sprintf("flood-%d", cycle))
		if resp, _ := forwardDashboardHTTP(t, admin, "GET", "/api/diagnostics", "", dashboardHost, ""); resp.StatusCode != 200 {
			t.Fatalf("admin diagnostics failed during overload cycle %d: %d", cycle, resp.StatusCode)
		}

		mu.Lock()
		for _, c := range flood {
			_ = c.Close()
		}
		mu.Unlock()

		recoverDeadline := time.Now().Add(3 * time.Second)
		for (stats.pendingDetections.Load() != 0 || stats.activeSSH.Load() != 2) && time.Now().Before(recoverDeadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if stats.pendingDetections.Load() != 0 || stats.activeSSH.Load() != 2 {
			t.Fatalf("cycle %d did not recover baseline counts: pendingDetect=%d activeSSH=%d",
				cycle, stats.pendingDetections.Load(), stats.activeSSH.Load())
		}
		fresh := dialRoleSSH(t, addr, hostKey, "player", "test")
		freshFwd, err := fresh.Dial("tcp", "localhost:25565")
		if err != nil {
			t.Fatalf("fresh player forward after cycle %d: %v", cycle, err)
		}
		assertEcho(freshFwd, "recovered")
		_ = freshFwd.Close()
		_ = fresh.Close()
	}

	if stats.rejectedConnections.Load() == 0 {
		t.Fatal("expected rejectedConnections > 0 when exceeding 64-connection global cap")
	}
	_ = fwd.Close()
	_ = player.Close()
	_ = admin.Close()
	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serveSSHListener did not exit")
	}
}
