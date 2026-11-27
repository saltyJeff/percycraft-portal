package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

var containerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

type lifecycleState struct {
	State     string     `json:"state"`
	Running   bool       `json:"running"`
	Ready     bool       `json:"ready"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

type lifecycleController struct {
	token  string
	docker func(context.Context, string) (string, error)
	active atomic.Pointer[string]
}

func readLifecycleToken(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256 {
		return "", errors.New("lifecycle credential must be a small regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("could not open lifecycle credential")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 257))
	token := strings.TrimSpace(string(b))
	if err != nil || len(b) > 256 || !runnerToken.MatchString(token) {
		return "", errors.New("invalid lifecycle credential")
	}
	return token, nil
}

func (c *lifecycleController) observed(ctx context.Context) (lifecycleState, error) {
	s, err := c.docker(ctx, "inspect")
	if err != nil {
		return lifecycleState{State: "UNREACHABLE"}, err
	}
	status, health, ok := strings.Cut(strings.TrimSpace(s), " ")
	if !ok {
		return lifecycleState{State: "UNREACHABLE"}, errors.New("invalid Docker state")
	}
	switch status {
	case "running":
		state := "STARTING"
		result := lifecycleState{State: state, Running: true}
		health, rawStarted, _ := strings.Cut(health, " ")
		switch health {
		case "healthy":
			result.State, result.Ready = "RUNNING", true
		case "unhealthy":
			result.State = "FAILED"
		}
		if started, err := time.Parse(time.RFC3339Nano, rawStarted); err == nil && !started.IsZero() {
			result.StartedAt = &started
		}
		return result, nil
	case "created", "exited":
		return lifecycleState{State: "STOPPED"}, nil
	case "restarting":
		return lifecycleState{State: "RESTARTING"}, nil
	default:
		return lifecycleState{State: "FAILED"}, nil
	}
}

func (c *lifecycleController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+c.token)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	action := strings.TrimPrefix(r.URL.Path, "/")
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		http.Error(w, "no request parameters accepted", 400)
		return
	}
	if r.Method == http.MethodGet && action == "status" {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		state, err := c.observed(ctx)
		if pending := c.active.Load(); pending != nil && err == nil {
			state.State = *pending
		}
		writeLifecycle(w, state)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "not found", 404)
		return
	}
	pending, ok := map[string]string{"start": "STARTING", "stop": "STOPPING", "restart": "RESTARTING"}[action]
	if !ok {
		http.Error(w, "not found", 404)
		return
	}
	if !c.active.CompareAndSwap(nil, &pending) {
		http.Error(w, "lifecycle operation in progress", 409)
		return
	}
	defer c.active.Store(nil)
	// An accepted action is bounded but independent of the administrator's session.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 150*time.Second)
	defer cancel()
	if _, err := c.docker(ctx, action); err != nil {
		http.Error(w, "lifecycle operation did not complete; check status before retrying", 503)
		return
	}
	for {
		state, err := c.observed(ctx)
		if err == nil && ((action == "stop" && state.State == "STOPPED") || (action != "stop" && state.Ready)) {
			writeLifecycle(w, state)
			return
		}
		select {
		case <-ctx.Done():
			http.Error(w, "target state not observed; check status before retrying", 503)
			return
		case <-time.After(time.Second):
		}
	}
}

func writeLifecycle(w http.ResponseWriter, s lifecycleState) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s)
}

func runLifecycleHost(socket, secret, id string) error {
	if !containerID.MatchString(id) || !filepath.IsAbs(socket) {
		return errors.New("provide a full container ID and an absolute Unix socket path")
	}
	token, err := readLifecycleToken(secret)
	if err != nil {
		return err
	}
	bin, err := exec.LookPath("docker")
	if err != nil {
		return err
	}
	c := &lifecycleController{token: token, docker: func(ctx context.Context, action string) (string, error) {
		var args []string
		switch action {
		case "inspect":
			args = []string{"inspect", "--type=container", "--format", `{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}} {{.State.StartedAt}}`}
		case "start":
			args = []string{"start"}
		case "stop", "restart":
			args = []string{action, "--timeout", "90"}
		default:
			return "", errors.New("unsupported lifecycle action")
		}
		b, err := exec.CommandContext(ctx, bin, append(args, id)...).Output()
		return string(b), err
	}}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer l.Close()
	// Bind in a protected directory; the portal also needs the distinct bearer token.
	if err := os.Chmod(socket, 0660); err != nil {
		return err
	}
	s := &http.Server{Handler: c, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 4 * time.Second, WriteTimeout: 155 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 2048}
	return s.Serve(l)
}

type lifecycleClient struct {
	token string
	http  *http.Client
}

func loadLifecycleClient() (*lifecycleClient, error) {
	socket, secret := os.Getenv("LIFECYCLE_SOCKET"), os.Getenv("LIFECYCLE_TOKEN_FILE")
	if socket == "" && secret == "" {
		return nil, nil
	}
	if !filepath.IsAbs(socket) {
		return nil, errors.New("LIFECYCLE_SOCKET must be an absolute Unix socket path")
	}
	token, err := readLifecycleToken(secret)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	}}
	return &lifecycleClient{token: token, http: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *lifecycleClient) request(action string) (lifecycleState, error) {
	var s lifecycleState
	method, timeout := http.MethodPost, 155*time.Second
	if action == "status" {
		method, timeout = http.MethodGet, 4*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://lifecycle/"+action, nil)
	if err != nil {
		return s, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return s, errors.New("controller unreachable; check status before retrying")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return s, fmt.Errorf("controller returned HTTP %d; check status before retrying", resp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&s)
	return s, err
}
