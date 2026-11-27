package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"time"
)

//go:embed static/dashboard.html static/accounts.html
var dashboardTemplateFS embed.FS

var dashboardTemplates = template.Must(template.ParseFS(dashboardTemplateFS, "static/dashboard.html", "static/accounts.html"))

type dashboardDiagnostics struct {
	UptimeSeconds             int64  `json:"uptime_seconds"`
	ActiveSSHConnections      int64  `json:"active_ssh_connections"`
	ActiveGameplayConnections int64  `json:"active_gameplay_connections"`
	PendingDetections         int64  `json:"pending_detections"`
	PendingAuthentications    int64  `json:"pending_authentications"`
	RejectedConnections       int64  `json:"rejected_connections"`
	RejectedAuthentications   int64  `json:"rejected_authentications"`
	RunnerConfigured          bool   `json:"runner_configured"`
	RunnerConnected           bool   `json:"runner_connected"`
	MemoryAllocBytes          uint64 `json:"memory_alloc_bytes"`
	MemorySysBytes            uint64 `json:"memory_sys_bytes"`
	Goroutines                int    `json:"goroutines"`
}

func (d *dashboard) diagnosticsSnapshot() dashboardDiagnostics {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	diag := dashboardDiagnostics{
		RunnerConfigured: d.runner != nil,
		MemoryAllocBytes: mem.Alloc,
		MemorySysBytes:   mem.Sys,
		Goroutines:       runtime.NumGoroutine(),
	}
	if d.runner != nil {
		_, diag.RunnerConnected = d.runner.history(0)
	}
	if d.status != nil && d.status.stats != nil {
		s := d.status.stats
		if !s.startedAt.IsZero() {
			diag.UptimeSeconds = int64(time.Since(s.startedAt) / time.Second)
		}
		diag.ActiveSSHConnections = s.activeSSH.Load()
		diag.ActiveGameplayConnections = s.activeGameplay.Load()
		diag.PendingDetections = s.pendingDetections.Load()
		diag.PendingAuthentications = s.pendingAuths.Load()
		diag.RejectedConnections = s.rejectedConnections.Load()
		diag.RejectedAuthentications = s.rejectedAuths.Load()
	}
	return diag
}

//go:embed static/dashboard.js
var dashboardJS []byte

//go:embed static/dashboard.css
var dashboardCSS []byte

func (d *dashboard) serveConsoleEvents(w http.ResponseWriter, r *http.Request) {
	if d.runner == nil {
		http.Error(w, "Runner not configured", 503)
		return
	}
	sub, ok := d.runner.subscribe()
	if !ok {
		http.Error(w, "Console subscription limit reached", 429)
		return
	}
	defer d.runner.unsubscribe(sub)
	w.Header().Set("Content-Type", "text/event-stream")
	ctrl := http.NewResponseController(w)
	emit := func(s string) bool {
		if ctrl.SetWriteDeadline(time.Now().Add(3*time.Second)) != nil {
			return false
		}
		if _, err := io.WriteString(w, s); err != nil {
			return false
		}
		return ctrl.Flush() == nil
	}
	_, online := d.runner.history(0)
	if !emit(fmt.Sprintf("retry: 5000\nevent: runner\ndata: %t\n\n", online)) {
		return
	}
	ping := time.NewTicker(4 * time.Second)
	defer ping.Stop()
	expiry := time.NewTimer(5 * time.Minute)
	defer expiry.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-expiry.C:
			return
		case <-ping.C:
			_, online := d.runner.history(0)
			if !emit(fmt.Sprintf("event: runner\ndata: %t\n\n", online)) {
				return
			}
		case line, ok := <-sub:
			if !ok {
				return
			}
			data, _ := json.Marshal(line)
			if !emit("data: " + string(data) + "\n\n") {
				return
			}
		}
	}
}

func (d *dashboard) serveLifecycle(w http.ResponseWriter, r *http.Request, action string) {
	if d.lifecycle == nil {
		http.Error(w, "Lifecycle controller not configured", 503)
		return
	}
	if action == "status" {
		state, err := d.lifecycle.request("status")
		if err != nil {
			state.State = "UNREACHABLE"
		}
		view := struct {
			lifecycleState
			Pending bool   `json:"pending"`
			Result  string `json:"result,omitempty"`
		}{lifecycleState: state, Pending: d.lifecycleBusy.Load()}
		if result := d.lifecycleResult.Load(); result != nil && !view.Pending {
			view.Result = *result
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(view)
		return
	}
	if action == "stop" || action == "restart" {
		value, ok := dashboardField(w, r, "confirm")
		if !ok {
			return
		}
		if value != "yes" {
			http.Error(w, "Confirmation required", 400)
			return
		}
	} else if r.ContentLength != 0 {
		http.Error(w, "Unexpected request body", 400)
		return
	}
	if !d.lifecycleBusy.CompareAndSwap(false, true) {
		http.Error(w, "Lifecycle operation in progress", 409)
		return
	}
	slog.Info("Dashboard lifecycle operation queued", "action", action)
	go func() {
		defer d.lifecycleBusy.Store(false)
		state, err := d.lifecycle.request(action)
		var result string
		if err != nil {
			result = "Operation did not confirm completion; check status before retrying."
		} else {
			result = "Observed state: " + state.State
		}
		d.lifecycleResult.Store(&result)
	}()
	w.WriteHeader(http.StatusAccepted)
}
