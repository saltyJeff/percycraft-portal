package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/crypto/ssh"
)

func TestDashboardLifecycle(t *testing.T) {
	entered := make(chan struct{}, 1)
	unblock := make(chan struct{})
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("missing controller authorization")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/restart" {
			entered <- struct{}{}
			select {
			case <-unblock:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = io.WriteString(w, `{"state":"RUNNING","ready":true,"running":true}`)
	}))
	defer controller.Close()
	defer close(unblock)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		request := r.Clone(r.Context())
		request.URL.Host = strings.TrimPrefix(controller.URL, "http://")
		return controller.Client().Transport.RoundTrip(request)
	})
	d := &dashboard{lifecycle: &lifecycleClient{token: "fixture-secret", http: &http.Client{Transport: transport}}}
	call := func(method, path, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = dashboardHost
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://"+dashboardHost)
		r = r.WithContext(context.WithValue(r.Context(), dashboardContextKey{}, context.Background()))
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d (%s), want %d", method, path, w.Code, w.Body.String(), want)
		}
		return w.Body.String()
	}
	call("POST", "/api/lifecycle/restart", "confirm=no", 400)
	call("GET", "/api/lifecycle/restart", "", 404)
	call("POST", "/api/lifecycle/restart", "confirm=yes", 202)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("no restart sent")
	}
	call("POST", "/api/lifecycle/start", "", 409)
	if body := call("GET", "/api/lifecycle/status", "", 200); !strings.Contains(body, `"pending":true`) {
		t.Fatal(body)
	}
	unblock <- struct{}{}
	until := time.Now().Add(time.Second)
	for d.lifecycleBusy.Load() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if body := call("GET", "/api/lifecycle/status", "", 200); !strings.Contains(body, "Observed state: RUNNING") {
		t.Fatal(body)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDashboardConsoleEvents(t *testing.T) {
	runner := &runnerConsole{}
	d := &dashboard{runner: runner}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { d.serveConsoleEvents(w, r) }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected SSE response: %v", response.Status)
	}
	runner.mu.Lock()
	for sub := range runner.watchers {
		sub <- "line one\nline two"
	}
	runner.mu.Unlock()
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		if scanner.Text() == `data: "line one\nline two"` {
			cancel()
			return
		}
	}
	t.Fatalf("missing console event: %v", scanner.Err())
}

func TestDashboardSSHCloseTerminatesSSE(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &runnerConsole{}
	status := &externalStatus{expires: time.Now().Add(time.Hour), stats: newPortalStats()}
	d := newDashboard(ctx, status, runner, nil, nil)
	addr, key := startDashboardTestSSH(t, "127.0.0.1:1", runner, nil, nil, d)
	admin := dialDashboardTestSSH(t, addr, key, "admin")

	ch, err := admin.Dial("tcp", "localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	req, err := http.NewRequest("GET", "http://"+dashboardHost+"/api/console/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := req.Write(ch); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(ch), req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected SSE response: %v", resp.Status)
	}
	scanner := bufio.NewScanner(resp.Body)
	sawRunner := false
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "event: runner") {
			sawRunner = true
			break
		}
	}
	if !sawRunner {
		t.Fatalf("did not receive initial runner SSE event: %v", scanner.Err())
	}
	runner.mu.Lock()
	watchersBefore := len(runner.watchers)
	runner.mu.Unlock()
	if watchersBefore != 1 {
		t.Fatalf("expected 1 watcher, got %d", watchersBefore)
	}

	done := make(chan error, 1)
	go func() {
		for scanner.Scan() {
		}
		done <- scanner.Err()
	}()
	_ = admin.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE stream did not terminate after SSH close")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		n := len(runner.watchers)
		runner.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("SSE watcher leaked after SSH close")
}

func TestDashboardResourceLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &runnerConsole{}
	status := &externalStatus{expires: time.Now().Add(time.Hour), stats: newPortalStats()}
	d := newDashboard(ctx, status, runner, nil, nil)
	addr, key := startDashboardTestSSH(t, "127.0.0.1:1", runner, nil, nil, d)
	admin := dialDashboardTestSSH(t, addr, key, "admin")

	// 1. Oversized HTTP headers (> MaxHeaderBytes + Go's 4 KiB slop) rejected.
	c, err := admin.Dial("tcp", "localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "http://"+dashboardHost+"/", nil)
	req.Header.Set("X-Filler", strings.Repeat("a", 9000))
	_ = req.Write(c)
	if resp, err := http.ReadResponse(bufio.NewReader(c), req); err != nil || resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		c.Close()
		t.Fatalf("expected 431 for oversized headers, got resp=%v err=%v", resp, err)
	} else {
		resp.Body.Close()
	}
	c.Close()

	// 2. Excessive SSE subscriptions (> 8) rejected with 429.
	var subs []chan string
	for i := 0; i < 8; i++ {
		sub, ok := runner.subscribe()
		if !ok {
			t.Fatalf("subscribe %d failed early", i)
		}
		subs = append(subs, sub)
	}
	if resp, _ := forwardDashboardHTTP(t, admin, "GET", "/api/console/events", "", dashboardHost, ""); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for 9th subscriber, got %d", resp.StatusCode)
	}
	for _, sub := range subs {
		runner.unsubscribe(sub)
	}

	// 3. Slow SSE subscriber is dropped cleanly without blocking fast subscriber.
	slowSub, ok := runner.subscribe()
	if !ok {
		t.Fatal("slow subscribe failed")
	}
	fastSub, ok := runner.subscribe()
	if !ok {
		t.Fatal("fast subscribe failed")
	}
	defer runner.unsubscribe(fastSub)
	wsMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{runnerProtocol}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = wsjson.Write(r.Context(), ws, runnerMessage{Type: "logHistory"})
		for i := 0; i < 25; i++ {
			if wsjson.Write(r.Context(), ws, runnerMessage{Type: "stdout", Data: fmt.Sprintf("line-%d", i)}) != nil {
				return
			}
		}
		<-r.Context().Done()
	}))
	defer wsMock.Close()
	runner.endpoint = "ws" + strings.TrimPrefix(wsMock.URL, "http")
	runner.origin = wsMock.URL
	rCtx, rCancel := context.WithCancel(ctx)
	go runner.readSession(rCtx, wsMock.Client())
	for i := 0; i < 25; i++ {
		select {
		case got := <-fastSub:
			if got != fmt.Sprintf("line-%d", i) {
				t.Fatalf("fast subscriber got %q, want line-%d", got, i)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("fast subscriber blocked at line %d", i)
		}
	}
	rCancel()
	// Slow subscriber channel must have been closed once its 16-item buffer filled.
	drained := 0
	for range slowSub {
		drained++
		if drained > 16 {
			t.Fatal("slow subscriber exceeded 16-item buffer")
		}
	}

	// Wait briefly for prior channels to release their dashboard slots.
	slotWait := time.Now().Add(time.Second)
	for len(d.slots) > 0 && time.Now().Before(slotWait) {
		time.Sleep(5 * time.Millisecond)
	}
	// 4. Excessive concurrent HTTP forwards (> 16 global dashboard slots across admin sessions)
	// are rejected and release slots cleanly.
	admin2 := dialDashboardTestSSH(t, addr, key, "admin")
	admin3 := dialDashboardTestSSH(t, addr, key, "admin")
	var held []io.Closer
	for _, client := range []*ssh.Client{admin, admin, admin, admin, admin, admin,
		admin2, admin2, admin2, admin2, admin2, admin2,
		admin3, admin3, admin3, admin3} {
		conn, err := client.Dial("tcp", "localhost:8080")
		if err != nil {
			t.Fatalf("forward %d failed: %v", len(held), err)
		}
		held = append(held, conn)
	}
	if extra, err := admin3.Dial("tcp", "localhost:8080"); err == nil {
		extra.Close()
		for _, h := range held {
			h.Close()
		}
		t.Fatal("17th dashboard forward was not rejected")
	}
	for _, h := range held {
		h.Close()
	}
	// Wait briefly for slot release, then verify dashboard accepts again.
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := admin.Dial("tcp", "localhost:8080")
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard forward slots did not recover: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 5. Slow HTTP headers trigger ReadHeaderTimeout (3s).
	slowConn, err := admin.Dial("tcp", "localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	defer slowConn.Close()
	_, _ = io.WriteString(slowConn, "GET / HTTP/1.1\r\nHost: "+dashboardHost+"\r\n")
	closed := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		_, err := slowConn.Read(buf)
		closed <- err
	}()
	select {
	case err := <-closed:
		if err == nil {
			t.Fatal("expected stalled header connection to close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slow HTTP headers did not trigger ReadHeaderTimeout")
	}
}
