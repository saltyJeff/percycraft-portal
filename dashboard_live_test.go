package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
