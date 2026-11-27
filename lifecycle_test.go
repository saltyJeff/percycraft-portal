package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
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
