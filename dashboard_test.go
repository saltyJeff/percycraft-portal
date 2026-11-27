package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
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

func startDashboardTestSSH(t *testing.T, backend string, runner *runnerConsole, lifecycle *lifecycleClient, remembered *rememberedAuth, dash *dashboard) (string, ssh.PublicKey) {
	t.Helper()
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
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go handleSSHConnection(c, cfg, "0", backend, runner, lifecycle, remembered, dash)
		}
	}()
	return l.Addr().String(), signer.PublicKey()
}

func dialDashboardTestSSH(t *testing.T, addr string, hostKey ssh.PublicKey, role string) *ssh.Client {
	t.Helper()
	raw, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	c, ch, req, err := ssh.NewClientConn(raw, addr, &ssh.ClientConfig{
		User: role, Auth: []ssh.AuthMethod{ssh.Password("test")}, HostKeyCallback: ssh.FixedHostKey(hostKey),
	})
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(c, ch, req)
	t.Cleanup(func() { client.Close() })
	return client
}

func forwardDashboardHTTP(t *testing.T, client *ssh.Client, method, path, body, host, origin string) (*http.Response, []byte) {
	t.Helper()
	c, err := client.Dial("tcp", "localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, "http://"+host+path, bodyReader)
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if err := req.Write(c); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, data
}

func TestDashboardDiagnosticsAndHeaders(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stats := newPortalStats()
	stats.activeSSH.Store(2)
	stats.activeGameplay.Store(3)
	stats.pendingDetections.Store(1)
	stats.pendingAuths.Store(4)
	stats.rejectedConnections.Store(5)
	stats.rejectedAuths.Store(6)
	status := &externalStatus{reachable: true, expires: time.Now().Add(time.Hour), stats: stats}
	const runnerSecret = "super-secret-runner-token-0123456789"
	runner := &runnerConsole{password: runnerSecret, writes: make(chan struct{}, 1)}
	d := newDashboard(ctx, status, runner, nil, nil)
	addr, key := startDashboardTestSSH(t, "127.0.0.1:1", runner, nil, nil, d)
	player := dialDashboardTestSSH(t, addr, key, "player")
	admin := dialDashboardTestSSH(t, addr, key, "admin")

	// Raw runner forwarding must be unavailable to both player and admin.
	for _, client := range []*ssh.Client{player, admin} {
		if c, err := client.Dial("tcp", "localhost:8081"); err == nil {
			c.Close()
			t.Fatal("raw runner forwarding was permitted")
		}
	}

	resp, body := forwardDashboardHTTP(t, admin, "GET", "/api/diagnostics", "", dashboardHost, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/diagnostics: %d %s", resp.StatusCode, body)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP header: %q", csp)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers: %+v", resp.Header)
	}
	var diag dashboardDiagnostics
	if err := json.Unmarshal(body, &diag); err != nil {
		t.Fatal(err)
	}
	if diag.ActiveSSHConnections != 2 || diag.ActiveGameplayConnections != 3 ||
		diag.PendingDetections != 1 || diag.PendingAuthentications != 4 ||
		diag.RejectedConnections != 5 || diag.RejectedAuthentications != 6 ||
		!diag.RunnerConfigured || diag.RunnerConnected || diag.MemoryAllocBytes == 0 || diag.Goroutines == 0 {
		t.Fatalf("unexpected diagnostics payload: %+v", diag)
	}

	for _, path := range []string{"/", "/console", "/dashboard.js", "/dashboard.css", "/api/console/history"} {
		r, content := forwardDashboardHTTP(t, admin, "GET", path, "", dashboardHost, "")
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", path, r.StatusCode)
		}
		if bytes.Contains(content, []byte(runnerSecret)) {
			t.Fatalf("runner secret leaked on %s", path)
		}
		if path == "/" && !bytes.Contains(content, []byte(`id="portal-diagnostics"`)) {
			t.Fatal("Status tab missing portal diagnostics section")
		}
	}
}

func TestDashboardMultipleSessions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	status := &externalStatus{reachable: true, expires: time.Now().Add(time.Hour), stats: newPortalStats()}
	d := newDashboard(ctx, status, nil, nil, nil)
	addr, key := startDashboardTestSSH(t, "127.0.0.1:1", nil, nil, nil, d)
	admin1 := dialDashboardTestSSH(t, addr, key, "admin")
	admin2 := dialDashboardTestSSH(t, addr, key, "admin")

	if resp, _ := forwardDashboardHTTP(t, admin1, "GET", "/api/status", "", dashboardHost, ""); resp.StatusCode != 200 {
		t.Fatalf("admin1 status failed: %d", resp.StatusCode)
	}
	if resp, _ := forwardDashboardHTTP(t, admin2, "GET", "/api/diagnostics", "", dashboardHost, ""); resp.StatusCode != 200 {
		t.Fatalf("admin2 diagnostics failed: %d", resp.StatusCode)
	}
	_ = admin1.Close()
	if resp, _ := forwardDashboardHTTP(t, admin2, "GET", "/api/status", "", dashboardHost, ""); resp.StatusCode != 200 {
		t.Fatalf("admin2 failed after admin1 closed: %d", resp.StatusCode)
	}
}

func TestDashboardSharedAdminState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, err := openRemembered(filepath.Join(t.TempDir(), "auth.db"), nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if err := a.grant([16]byte{7}, "SharedUser", time.Now().UTC().Truncate(time.Second)); err != nil {
		t.Fatal(err)
	}

	commands := make(chan runnerMessage, 2)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			var msg runnerMessage
			if wsjson.Read(r.Context(), ws, &msg) != nil {
				return
			}
			commands <- msg
		}
	}))
	defer wsServer.Close()
	wsConn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(wsServer.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.CloseNow()
	runner := &runnerConsole{conn: wsConn, writes: make(chan struct{}, 1)}
	runner.mu.Lock()
	runner.appendLocked("shared console line")
	runner.mu.Unlock()

	lcServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"state":"RUNNING","ready":true,"running":true}`)
	}))
	defer lcServer.Close()
	lc := &lifecycleClient{http: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		req := r.Clone(r.Context())
		req.URL.Host = strings.TrimPrefix(lcServer.URL, "http://")
		return lcServer.Client().Transport.RoundTrip(req)
	})}}

	status := &externalStatus{reachable: true, expires: time.Now().Add(time.Hour), stats: newPortalStats(), remembered: a}
	d := newDashboard(ctx, status, runner, a, lc)
	addr, key := startDashboardTestSSH(t, "127.0.0.1:1", runner, lc, a, d)
	admin := dialDashboardTestSSH(t, addr, key, "admin")

	// Shared remembered account list and revocation across TUI and dashboard.
	tuiOut := runSSHShellCommands(t, admin, "auth-list", "status", "logs", "console say from-tui")
	if !strings.Contains(tuiOut, "SharedUser") || !strings.Contains(tuiOut, "Lifecycle: RUNNING") || !strings.Contains(tuiOut, "shared console line") {
		t.Fatalf("unexpected SSH TUI output: %s", tuiOut)
	}
	select {
	case msg := <-commands:
		if msg.Data != "say from-tui" {
			t.Fatalf("unexpected runner command: %+v", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("runner missed TUI command")
	}

	if resp, body := forwardDashboardHTTP(t, admin, "GET", "/authorizations", "", dashboardHost, ""); resp.StatusCode != 200 || !bytes.Contains(body, []byte("SharedUser")) {
		t.Fatalf("dashboard missing shared grant: %d %s", resp.StatusCode, body)
	}
	if resp, _ := forwardDashboardHTTP(t, admin, "POST", "/api/authorizations/revoke", "id=1", dashboardHost, "http://"+dashboardHost); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("dashboard revoke failed: %d", resp.StatusCode)
	}
	tuiAfter := runSSHShellCommands(t, admin, "auth-list")
	if !strings.Contains(tuiAfter, "No remembered accounts.") {
		t.Fatalf("TUI did not observe dashboard revocation: %s", tuiAfter)
	}
	if resp, body := forwardDashboardHTTP(t, admin, "GET", "/api/console/history", "", dashboardHost, ""); resp.StatusCode != 200 || !bytes.Contains(body, []byte("shared console line")) {
		t.Fatalf("dashboard missing shared runner history: %d %s", resp.StatusCode, body)
	}
	if resp, body := forwardDashboardHTTP(t, admin, "GET", "/api/lifecycle/status", "", dashboardHost, ""); resp.StatusCode != 200 || !bytes.Contains(body, []byte(`"state":"RUNNING"`)) {
		t.Fatalf("dashboard missing shared lifecycle state: %d %s", resp.StatusCode, body)
	}
}

func TestDashboardDisabledPreservesSSH(t *testing.T) {
	paper, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer paper.Close()
	go func() {
		for {
			c, err := paper.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.WriteString(conn, "PAPER_OK")
			}(c)
		}
	}()

	addr, key := startDashboardTestSSH(t, paper.Addr().String(), nil, nil, nil, nil)
	player := dialDashboardTestSSH(t, addr, key, "player")
	admin := dialDashboardTestSSH(t, addr, key, "admin")

	for _, client := range []*ssh.Client{player, admin} {
		if c, err := client.Dial("tcp", "localhost:8080"); err == nil {
			c.Close()
			t.Fatal("disabled dashboard still accepted forward")
		}
	}
	fwd, err := player.Dial("tcp", "localhost:25565")
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()
	got, err := io.ReadAll(fwd)
	if err != nil || string(got) != "PAPER_OK" {
		t.Fatalf("gameplay forwarding failed when dashboard disabled: %q, %v", got, err)
	}
	shellOut := runSSHShellCommands(t, admin, "status")
	if !strings.Contains(shellOut, "Paper TCP endpoint reachable.") {
		t.Fatalf("admin SSH shell failed when dashboard disabled: %s", shellOut)
	}
}
