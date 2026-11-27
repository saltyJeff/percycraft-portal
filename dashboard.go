package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const dashboardHost = "127.0.0.1:8080"
const dashboardCookie = "percycraft_dashboard"

type dashboard struct {
	connections chan net.Conn
	slots       chan struct{}
	done        chan struct{}
	closeOnce   sync.Once
	status      *externalStatus
}

type dashboardAddr struct{}

func (dashboardAddr) Network() string { return "ssh" }
func (dashboardAddr) String() string  { return "percycraft-dashboard" }
func (d *dashboard) Addr() net.Addr   { return dashboardAddr{} }
func (d *dashboard) Close() error     { d.closeOnce.Do(func() { close(d.done) }); return nil }
func (d *dashboard) Accept() (net.Conn, error) {
	select {
	case c := <-d.connections:
		return c, nil
	case <-d.done:
		return nil, net.ErrClosed
	}
}

type dashboardSession struct {
	ctx                      context.Context
	mu                       sync.Mutex
	token, session           [32]byte
	tokenUntil, sessionUntil time.Time
}
type dashboardContextKey struct{}
type dashboardConn struct {
	net.Conn
	owner *dashboardSession
}

func newDashboard(ctx context.Context, status *externalStatus) *dashboard {
	d := &dashboard{connections: make(chan net.Conn), slots: make(chan struct{}, 16), done: make(chan struct{}), status: status}
	srv := &http.Server{Handler: d, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 4096,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, dashboardContextKey{}, c.(*dashboardConn).owner)
		}}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	go func() { _ = srv.Serve(d) }()
	return d
}

func (d *dashboard) forward(ch ssh.NewChannel, s *dashboardSession, closeTransport func()) {
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	default:
		_ = ch.Reject(ssh.ResourceShortage, "dashboard busy")
		return
	}
	c, reqs, err := ch.Accept()
	if err != nil {
		return
	}
	requestsDone := make(chan struct{})
	go func() { defer close(requestsDone); ssh.DiscardRequests(reqs) }()
	// Channel.Close needs the peer to acknowledge it. Keep the permit until
	// the channel is gone, even if that means closing an unresponsive transport.
	defer func() {
		timer := time.AfterFunc(3*time.Second, closeTransport)
		defer timer.Stop()
		_ = c.Close()
		<-requestsDone
	}()
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	stop := context.AfterFunc(s.ctx, func() { _ = local.Close(); _ = remote.Close() })
	defer stop()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case d.connections <- &dashboardConn{local, s}:
	case <-s.ctx.Done():
		return
	case <-d.done:
		return
	case <-timer.C:
		return
	}
	ended := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remote, c); ended <- struct{}{} }()
	go func() { _, _ = io.Copy(c, remote); ended <- struct{}{} }()
	<-ended
	_ = remote.Close()
	// A relay may still be blocked inside SSH. Hold its permit until it exits.
	kill := time.AfterFunc(3*time.Second, closeTransport)
	defer kill.Stop()
	_ = c.Close()
	<-ended
}

func dashboardSecret() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *dashboardSession) issue() string {
	token := dashboardSecret()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = sha256.Sum256([]byte(token))
	s.tokenUntil = time.Now().Add(2 * time.Minute)
	return token
}
func (s *dashboardSession) redeem(token string) (string, bool) {
	if len(token) != 64 || s.ctx.Err() != nil {
		return "", false
	}
	digest := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.tokenUntil) || subtle.ConstantTimeCompare(s.token[:], digest[:]) != 1 {
		return "", false
	}
	s.token = [32]byte{}
	s.tokenUntil = time.Time{}
	secret := dashboardSecret()
	s.session = sha256.Sum256([]byte(secret))
	s.sessionUntil = time.Now().Add(time.Hour)
	return secret, true
}
func (s *dashboardSession) authorized(r *http.Request) bool {
	cookie, err := r.Cookie(dashboardCookie)
	if err != nil || len(cookie.Value) != 64 || s.ctx.Err() != nil {
		return false
	}
	digest := sha256.Sum256([]byte(cookie.Value))
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Before(s.sessionUntil) && subtle.ConstantTimeCompare(s.session[:], digest[:]) == 1
}

var dashboardPage = template.Must(template.New("dashboard").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light dark"><title>Percycraft admin</title>
<main><h1>Percycraft administration</h1>{{if .Authorized}}
<dl><dt>Paper</dt><dd>{{if .Reachable}}Reachable{{else}}Unavailable{{end}}</dd><dt>Players</dt><dd>{{.Online}} / {{.Max}}</dd></dl><p><a href="/">Refresh status</a></p>
{{else}}<form method="post" action="/session"><label for="token">One-time token from the SSH dashboard command</label><br><input id="token" name="token" type="password" required maxlength="64" autocomplete="off"><button>Sign in</button></form>{{end}}</main></html>`))

func (d *dashboard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	s, ok := r.Context().Value(dashboardContextKey{}).(*dashboardSession)
	if !ok || s.ctx.Err() != nil || r.Host != dashboardHost || r.URL.IsAbs() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	origin := r.Header.Values("Origin")
	if len(origin) > 1 || (len(origin) == 1 && origin[0] != "http://"+dashboardHost) || (r.Method == http.MethodPost && len(origin) != 1) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if r.URL.RawQuery != "" {
		http.Error(w, "Unexpected query", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/session" {
		r.Body = http.MaxBytesReader(w, r.Body, 256)
		if err := r.ParseForm(); err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				http.Error(w, "Request too large", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "Invalid form", http.StatusBadRequest)
			}
			return
		}
		if len(r.PostForm) != 1 || len(r.PostForm["token"]) != 1 {
			http.Error(w, "Invalid form", http.StatusBadRequest)
			return
		}
		secret, ok := s.redeem(r.PostForm.Get("token"))
		if !ok {
			http.Error(w, "Invalid or expired token", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: dashboardCookie, Value: secret, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 3600})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodGet || (r.URL.Path != "/" && r.URL.Path != "/api/status") {
		http.NotFound(w, r)
		return
	}
	view := struct {
		Authorized bool `json:"-"`
		Reachable  bool `json:"reachable"`
		Online     int  `json:"online"`
		Max        int  `json:"max"`
	}{Authorized: s.authorized(r)}
	if r.URL.Path == "/api/status" && !view.Authorized {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if view.Authorized {
		snapshot, reachable := d.status.snapshot()
		view.Reachable = reachable
		view.Online = snapshot.Players.Online
		view.Max = snapshot.Players.Max
	}
	if r.URL.Path == "/api/status" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(view)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashboardPage.Execute(w, view)
}
