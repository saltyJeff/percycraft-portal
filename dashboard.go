package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

const dashboardHost = "127.0.0.1:8080"
const dashboardLocalhost = "localhost:8080"

type dashboard struct {
	connections     chan net.Conn
	slots           chan struct{}
	done            chan struct{}
	closeOnce       sync.Once
	status          *externalStatus
	runner          *runnerConsole
	remembered      *rememberedAuth
	lifecycle       *lifecycleClient
	lifecycleBusy   atomic.Bool
	lifecycleResult atomic.Pointer[string]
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

type dashboardContextKey struct{}
type dashboardConn struct {
	net.Conn
	owner context.Context
}

func newDashboard(ctx context.Context, status *externalStatus, runner *runnerConsole, remembered *rememberedAuth, lifecycle *lifecycleClient) *dashboard {
	d := &dashboard{connections: make(chan net.Conn), slots: make(chan struct{}, 16), done: make(chan struct{}), status: status, runner: runner, remembered: remembered, lifecycle: lifecycle}
	srv := &http.Server{Handler: d, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 4096,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, dashboardContextKey{}, c.(*dashboardConn).owner)
		}}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	go func() { _ = srv.Serve(d) }()
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for ctx.Err() == nil {
			status.observedStatus()
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return d
}

func (d *dashboard) forward(ch ssh.NewChannel, owner context.Context, closeTransport func()) {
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
	stop := context.AfterFunc(owner, func() { _ = local.Close(); _ = remote.Close() })
	defer stop()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case d.connections <- &dashboardConn{local, owner}:
	case <-owner.Done():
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

func (d *dashboard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := r.Context().Value(dashboardContextKey{}).(context.Context)
	if !ok || owner.Err() != nil || (r.Host != dashboardHost && r.Host != dashboardLocalhost) || r.URL.IsAbs() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	origin := r.Header.Values("Origin")
	if len(origin) > 1 || (len(origin) == 1 && origin[0] != "http://"+r.Host) || (r.Method == http.MethodPost && len(origin) != 1) {
		http.Error(w, "Dashboard requires a matching browser Origin", http.StatusForbidden)
		return
	}
	if r.URL.RawQuery != "" {
		http.Error(w, "Unexpected query", http.StatusBadRequest)
		return
	}
	if d.serveAdmin(w, r) {
		return
	}
	if r.Method != http.MethodGet || (r.URL.Path != "/" && r.URL.Path != "/console" && r.URL.Path != "/api/status") {
		http.NotFound(w, r)
		return
	}
	snapshot, reachable, since := d.status.observedStatus()
	var elapsed *int64
	uptime := "Unknown"
	if reachable && !since.IsZero() {
		duration := time.Since(since).Truncate(time.Second)
		seconds := int64(duration / time.Second)
		elapsed, uptime = &seconds, duration.String()
	} else if !reachable {
		uptime = "Unavailable"
	}
	view := struct {
		Reachable       bool   `json:"reachable"`
		Online          int    `json:"online"`
		Max             int    `json:"max"`
		ObservedSeconds *int64 `json:"observed_uptime_seconds"`
	}{reachable, snapshot.Players.Online, snapshot.Players.Max, elapsed}
	if r.URL.Path == "/api/status" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(view)
		return
	}
	diag := d.diagnosticsSnapshot()
	page := struct {
		Tab, Uptime, DiagUptime, DiagMemory string
		Reachable                           bool
		Online, Max                         int
		Console                             *dashboardConsole
		Lifecycle                           bool
		Diagnostics                         dashboardDiagnostics
	}{
		"status", uptime,
		(time.Duration(diag.UptimeSeconds) * time.Second).String(),
		fmt.Sprintf("%.1f MiB / %.1f MiB", float64(diag.MemoryAllocBytes)/(1<<20), float64(diag.MemorySysBytes)/(1<<20)),
		view.Reachable, view.Online, view.Max, nil, d.lifecycle != nil, diag,
	}
	if r.URL.Path == "/console" {
		page.Tab, page.Console = "console", d.consoleHistory()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashboardTemplates.ExecuteTemplate(w, "dashboard", page)
}
