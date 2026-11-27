package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestDashboardAdministration(t *testing.T) {
	a, err := openRemembered(filepath.Join(t.TempDir(), "auth.db"), nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	id := [16]byte{1}
	if err := a.grant(id, "TestPlayer", time.Now()); err != nil {
		t.Fatal(err)
	}
	runner := &runnerConsole{writes: make(chan struct{}, 1)}
	runner.lines = []string{`<script>alert("test")</script>`}
	status := &externalStatus{expires: time.Now().Add(time.Minute)}
	d := &dashboard{status: status, runner: runner, remembered: a}
	owner, cancel := context.WithCancel(context.Background())
	defer cancel()
	origin := "http://" + dashboardHost
	call := func(method, path, body, from string, trusted bool, expect int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = dashboardHost
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if from != "" {
			req.Header.Set("Origin", from)
		}
		if trusted {
			req = req.WithContext(context.WithValue(req.Context(), dashboardContextKey{}, owner))
		}
		w := httptest.NewRecorder()
		d.ServeHTTP(w, req)
		if w.Code != expect {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, expect, w.Body.String())
		}
		return w.Body.String()
	}
	statusPage := call("GET", "/", "", "", true, 200)
	if !strings.Contains(statusPage, "Observed Paper uptime") || strings.Contains(statusPage, `id="command-form"`) {
		t.Fatal("incorrect Status tab")
	}
	home := call("GET", "/console", "", "", true, 200)
	if strings.Contains(home, "<script>alert") || !strings.Contains(home, "&lt;script&gt;") {
		t.Fatal("console output was not escaped")
	}
	page := call("GET", "/authorizations", "", "", true, 200)
	if !strings.Contains(page, "TestPlayer") {
		t.Fatal("account listing is missing the username")
	}
	call("GET", "/api/authorizations/revoke", "", "", true, 404)
	call("POST", "/api/authorizations/revoke", "id=1", "", true, 403)
	call("POST", "/api/authorizations/revoke", "id=1", origin, false, 403)
	call("POST", "/api/authorizations/revoke", "id=1", origin, true, 303)
	if a.allows(id, time.Now()) {
		t.Fatal("revoked account still authorized")
	}
	if err := a.grant(id, "TestPlayer", time.Now()); err != nil {
		t.Fatal(err)
	}
	call("POST", "/api/authorizations/revoke-all", "confirm=no", origin, true, 400)
	if !a.allows(id, time.Now()) {
		t.Fatal("an unconfirmed request revoked accounts")
	}
	call("POST", "/api/authorizations/revoke-all", "confirm=yes", origin, true, 303)
	if a.allows(id, time.Now()) {
		t.Fatal("bulk revocation failed")
	}
	call("POST", "/api/console/command", url.Values{"command": {"say hi\nstop"}}.Encode(), origin, true, 400)
	call("POST", "/api/console/command", "command="+strings.Repeat("x", 5000), origin, true, 413)
	call("POST", "/api/console/command", "command=say+hello", "null", true, 403)
	call("POST", "/api/console/command", "command=say+hello", origin, true, 503)

	commands := make(chan runnerMessage, 1)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		var msg runnerMessage
		if wsjson.Read(ctx, ws, &msg) == nil {
			commands <- msg
		}
	}))
	defer mock.Close()
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(mock.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	runner.conn = conn
	call("POST", "/api/console/command", "command=say+hello", origin, true, 303)
	select {
	case msg := <-commands:
		if msg.Type != "stdin" || msg.Data != "say hello" {
			t.Fatalf("unexpected console message: %+v", msg)
		}
	case <-ctx.Done():
		t.Fatal("runner did not receive the command")
	}
}
