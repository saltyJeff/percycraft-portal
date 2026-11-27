package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestLifecycleControllerScopeAndTransitions(t *testing.T) {
	state := "running healthy"
	block, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var actions []string
	c := &lifecycleController{token: strings.Repeat("x", 32), docker: func(ctx context.Context, action string) (string, error) {
		if action == "stop" {
			close(block)
			<-release
		}
		mu.Lock()
		defer mu.Unlock()
		if action == "inspect" {
			return state, nil
		}
		actions = append(actions, action)
		if action == "stop" {
			state = "exited none"
		} else {
			state = "running healthy"
		}
		return "", nil
	}}
	call := func(method, path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		return w
	}
	if w := call(http.MethodPost, "/stop", "wrong"); w.Code != 401 {
		t.Fatalf("wrong token: %d", w.Code)
	}
	if w := call(http.MethodPost, "/exec", c.token); w.Code != 404 {
		t.Fatalf("unexpected operation: %d", w.Code)
	}
	if w := call(http.MethodPost, "/stop?id=other", c.token); w.Code != 400 {
		t.Fatalf("parameter accepted: %d", w.Code)
	}
	stopped := make(chan *httptest.ResponseRecorder, 1)
	go func() { stopped <- call(http.MethodPost, "/stop", c.token) }()
	<-block
	w := call(http.MethodPost, "/restart", c.token)
	pending := call(http.MethodGet, "/status", c.token)
	close(release)
	if w.Code != 409 || !strings.Contains(pending.Body.String(), `"STOPPING"`) {
		t.Fatalf("concurrent operation not serialized: %d, %s", w.Code, pending.Body)
	}
	for _, s := range []struct {
		w     *httptest.ResponseRecorder
		state string
	}{{<-stopped, "STOPPED"}, {call(http.MethodPost, "/start", c.token), "RUNNING"}, {call(http.MethodPost, "/restart", c.token), "RUNNING"}} {
		if s.w.Code != 200 || !strings.Contains(s.w.Body.String(), `"`+s.state+`"`) {
			t.Fatalf("expected %s: %d %s", s.state, s.w.Code, s.w.Body)
		}
	}
	if strings.Join(actions, ",") != "stop,start,restart" {
		t.Fatalf("actions = %v", actions)
	}
}

func TestLifecycleUnixSocketAndValidation(t *testing.T) {
	t.Setenv("LIFECYCLE_SOCKET", "")
	t.Setenv("LIFECYCLE_TOKEN_FILE", "")
	if c, err := loadLifecycleClient(); err != nil || c != nil {
		t.Fatalf("expected nil client when unset: %v, %v", c, err)
	}

	t.Setenv("LIFECYCLE_SOCKET", "relative.sock")
	if _, err := loadLifecycleClient(); err == nil {
		t.Fatal("accepted relative LIFECYCLE_SOCKET")
	}

	dir := t.TempDir()
	sock := filepath.Join(dir, "c.sock")
	tokenPath := filepath.Join(dir, "lifecycle.token")
	if err := os.WriteFile(tokenPath, []byte("too-short"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LIFECYCLE_SOCKET", sock)
	t.Setenv("LIFECYCLE_TOKEN_FILE", tokenPath)
	if _, err := loadLifecycleClient(); err == nil {
		t.Fatal("accepted invalid lifecycle token")
	}

	if err := runLifecycleHost(sock, tokenPath, "short-id"); err == nil {
		t.Fatal("accepted non-64-hex container ID")
	}
	if err := runLifecycleHost("relative.sock", tokenPath, strings.Repeat("a", 64)); err == nil {
		t.Fatal("accepted relative socket in runLifecycleHost")
	}

	token := strings.Repeat("A", 32)
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runLifecycleHost(sock, filepath.Join(dir, "missing"), strings.Repeat("a", 64)); err == nil {
		t.Fatal("accepted missing token file in runLifecycleHost")
	}

	// Verify observed state mappings and HTTP error paths.
	inspectOutput := "running starting 2026-11-27T12:00:00Z"
	var inspectErr error
	var actionErr error
	ctrl := &lifecycleController{token: token, docker: func(_ context.Context, action string) (string, error) {
		if action == "inspect" {
			return inspectOutput, inspectErr
		}
		return "", actionErr
	}}
	for _, tc := range []struct {
		raw, wantState string
		wantReady      bool
		wantStarted    bool
	}{
		{"running healthy 2026-11-27T12:00:00.123456Z", "RUNNING", true, true},
		{"running starting 2026-11-27T12:00:00Z", "STARTING", false, true},
		{"running unhealthy 2026-11-27T12:00:00Z", "FAILED", false, true},
		{"created none 0001-01-01T00:00:00Z", "STOPPED", false, false},
		{"exited none 0001-01-01T00:00:00Z", "STOPPED", false, false},
		{"restarting none 0001-01-01T00:00:00Z", "RESTARTING", false, false},
		{"paused none 0001-01-01T00:00:00Z", "FAILED", false, false},
	} {
		inspectOutput = tc.raw
		s, err := ctrl.observed(context.Background())
		if err != nil || s.State != tc.wantState || s.Ready != tc.wantReady || (s.StartedAt != nil) != tc.wantStarted {
			t.Fatalf("raw=%q: got %+v err=%v", tc.raw, s, err)
		}
	}
	inspectErr = errors.New("docker failed")
	if s, err := ctrl.observed(context.Background()); err == nil || s.State != "UNREACHABLE" {
		t.Fatalf("expected UNREACHABLE on inspect failure: %+v, %v", s, err)
	}
	inspectErr = nil
	actionErr = errors.New("start failed")
	req := httptest.NewRequest(http.MethodPost, "/start", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	ctrl.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on docker action error, got %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/stop", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	ctrl.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on GET /stop, got %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/stop", strings.NewReader("extra=1"))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	ctrl.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on POST /stop with body, got %d", w.Code)
	}

	// Serve over a real Unix domain socket and query via loadLifecycleClient().
	inspectOutput = "running healthy 2026-11-27T12:00:00Z"
	actionErr = nil
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: ctrl}
	defer srv.Close()
	go func() { _ = srv.Serve(l) }()

	client, err := loadLifecycleClient()
	if err != nil || client == nil {
		t.Fatalf("loadLifecycleClient over unix socket failed: %v", err)
	}
	state, err := client.request("status")
	if err != nil || state.State != "RUNNING" || !state.Ready || state.StartedAt == nil {
		t.Fatalf("unix socket status: %+v (%v)", state, err)
	}
}

func TestLifecycleEndToEndTUIAndDashboard(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "lc.sock")
	tokenPath := filepath.Join(dir, "lc.token")
	token := strings.Repeat("B", 32)
	if err := os.WriteFile(tokenPath, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	state := "running healthy 2026-11-27T12:00:00Z"
	restartEntered := make(chan struct{}, 1)
	restartRelease := make(chan struct{})
	ctrl := &lifecycleController{token: token, docker: func(_ context.Context, action string) (string, error) {
		if action == "restart" {
			restartEntered <- struct{}{}
			<-restartRelease
		}
		mu.Lock()
		defer mu.Unlock()
		switch action {
		case "inspect":
			return state, nil
		case "stop":
			state = "exited none 0001-01-01T00:00:00Z"
		case "start", "restart":
			state = "running healthy 2026-11-27T12:05:00Z"
		}
		return "", nil
	}}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: ctrl}
	defer srv.Close()
	go func() { _ = srv.Serve(l) }()

	t.Setenv("LIFECYCLE_SOCKET", sock)
	t.Setenv("LIFECYCLE_TOKEN_FILE", tokenPath)
	lc, err := loadLifecycleClient()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	status := &externalStatus{expires: time.Now().Add(time.Hour), stats: newPortalStats()}
	d := newDashboard(ctx, status, nil, nil, lc)
	addr, key := startDashboardTestSSH(t, "127.0.0.1:1", nil, lc, nil, d)
	player := dialDashboardTestSSH(t, addr, key, "player")
	admin := dialDashboardTestSSH(t, addr, key, "admin")

	if c, err := player.Dial("tcp", "localhost:8080"); err == nil {
		c.Close()
		t.Fatal("player opened dashboard forward")
	}
	playerShell := runSSHShellCommands(t, player, "start", "stop", "restart")
	if strings.Contains(playerShell, "Lifecycle:") {
		t.Fatalf("player ran lifecycle commands: %s", playerShell)
	}

	// Stop via SSH TUI, observe STOPPED from dashboard while runner is absent.
	out := runSSHShellCommands(t, admin, "stop")
	if !strings.Contains(out, "Lifecycle: STOPPED (ready: false)") {
		t.Fatalf("admin stop output: %s", out)
	}
	resp, body := forwardDashboardHTTP(t, admin, "GET", "/api/lifecycle/status", "", dashboardHost, "")
	if resp.StatusCode != 200 || !bytes.Contains(body, []byte(`"state":"STOPPED"`)) {
		t.Fatalf("dashboard did not observe STOPPED: %d %s", resp.StatusCode, body)
	}

	// Start via dashboard from fully stopped state, observe RUNNING in SSH TUI.
	resp, _ = forwardDashboardHTTP(t, admin, "POST", "/api/lifecycle/start", "", dashboardHost, "http://"+dashboardHost)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("dashboard start: %d", resp.StatusCode)
	}
	deadline := time.Now().Add(2 * time.Second)
	for d.lifecycleBusy.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	out = runSSHShellCommands(t, admin, "status")
	if !strings.Contains(out, "Lifecycle: RUNNING (ready: true)") {
		t.Fatalf("admin status after start: %s", out)
	}

	// Restart via dashboard serializes conflicting stop (409) and converges to RUNNING.
	resp, _ = forwardDashboardHTTP(t, admin, "POST", "/api/lifecycle/restart", "confirm=yes", dashboardHost, "http://"+dashboardHost)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("dashboard restart: %d", resp.StatusCode)
	}
	select {
	case <-restartEntered:
	case <-time.After(time.Second):
		t.Fatal("restart did not reach controller")
	}
	resp, _ = forwardDashboardHTTP(t, admin, "POST", "/api/lifecycle/stop", "confirm=yes", dashboardHost, "http://"+dashboardHost)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for conflicting stop, got %d", resp.StatusCode)
	}
	close(restartRelease)
	deadline = time.Now().Add(2 * time.Second)
	for d.lifecycleBusy.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	resp, body = forwardDashboardHTTP(t, admin, "GET", "/api/lifecycle/status", "", dashboardHost, "")
	if resp.StatusCode != 200 || !bytes.Contains(body, []byte("Observed state: RUNNING")) {
		t.Fatalf("dashboard restart did not converge to RUNNING: %d %s", resp.StatusCode, body)
	}
}

func TestLiveDockerLifecycle(t *testing.T) {
	address := os.Getenv("LIVE_LIFECYCLE_SSH_ADDRESS")
	if address == "" {
		t.Skip("requires the live Docker lifecycle fixture")
	}
	encoded, err := base64.StdEncoding.DecodeString(os.Getenv("LIVE_LIFECYCLE_SSH_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.ParsePublicKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	dial := func(user, pass string) *ssh.Client {
		raw, err := net.DialTimeout("tcp", address, 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { raw.Close() })
		c, ch, req, err := ssh.NewClientConn(raw, address, &ssh.ClientConfig{
			User: user, Auth: []ssh.AuthMethod{ssh.Password(pass)}, HostKeyCallback: ssh.FixedHostKey(hostKey),
		})
		if err != nil {
			t.Fatal(err)
		}
		client := ssh.NewClient(c, ch, req)
		t.Cleanup(func() { client.Close() })
		return client
	}

	player := dial("player", os.Getenv("LIVE_LIFECYCLE_PLAYER_PASSWORD"))
	admin := dial("admin", os.Getenv("LIVE_LIFECYCLE_ADMIN_PASSWORD"))

	if c, err := player.Dial("tcp", "localhost:8080"); err == nil {
		c.Close()
		t.Fatal("player opened dashboard forward")
	}
	if out := runSSHShellCommands(t, player, "start", "stop", "restart"); strings.Contains(out, "Lifecycle:") {
		t.Fatalf("player ran lifecycle command: %s", out)
	}

	getStatus := func() (state string, ready bool, pending bool, startedAt string) {
		t.Helper()
		_, body := forwardDashboardHTTP(t, admin, "GET", "/api/lifecycle/status", "", dashboardHost, "")
		var v struct {
			State     string `json:"state"`
			Ready     bool   `json:"ready"`
			Pending   bool   `json:"pending"`
			StartedAt string `json:"started_at"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatalf("decode lifecycle status %q: %v", body, err)
		}
		return v.State, v.Ready, v.Pending, v.StartedAt
	}
	waitPending := func(wantState string) string {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			st, _, pending, started := getStatus()
			if !pending && st == wantState {
				return started
			}
			time.Sleep(200 * time.Millisecond)
		}
		st, ready, pending, _ := getStatus()
		t.Fatalf("timed out waiting for %s (got state=%s ready=%t pending=%t)", wantState, st, ready, pending)
		return ""
	}

	// 1. Initial state is RUNNING.
	initialStarted := waitPending("RUNNING")

	// 2. Persistent stop keeps container stopped under restart: unless-stopped, controller stays reachable.
	resp, _ := forwardDashboardHTTP(t, admin, "POST", "/api/lifecycle/stop", "confirm=yes", dashboardHost, "http://"+dashboardHost)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("stop: %d", resp.StatusCode)
	}
	waitPending("STOPPED")
	time.Sleep(2 * time.Second)
	if st, _, _, _ := getStatus(); st != "STOPPED" {
		t.Fatalf("stopped container did not stay STOPPED: %s", st)
	}

	// 3. Start from fully stopped state via SSH TUI works without runner.
	if out := runSSHShellCommands(t, admin, "start"); !strings.Contains(out, "Lifecycle: RUNNING (ready: true)") {
		t.Fatalf("SSH TUI start from stopped failed: %s", out)
	}
	afterStart := waitPending("RUNNING")
	if afterStart == "" || afterStart == initialStarted {
		t.Fatalf("expected updated started_at after start: initial=%q after=%q", initialStarted, afterStart)
	}

	// 4. Graceful restart returns to RUNNING with a newer started_at.
	resp, _ = forwardDashboardHTTP(t, admin, "POST", "/api/lifecycle/restart", "confirm=yes", dashboardHost, "http://"+dashboardHost)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("restart: %d", resp.StatusCode)
	}
	afterRestart := waitPending("RUNNING")
	if afterRestart == "" || afterRestart == afterStart {
		t.Fatalf("expected updated started_at after restart: before=%q after=%q", afterStart, afterRestart)
	}
}
