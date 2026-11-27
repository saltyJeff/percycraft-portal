package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"unicode"
)

type dashboardConsole struct {
	Online bool     `json:"online"`
	Lines  []string `json:"lines"`
}

func (d *dashboard) consoleHistory() *dashboardConsole {
	if d.runner == nil {
		return nil
	}
	lines, online := d.runner.history(40)
	return &dashboardConsole{online, lines}
}

func dashboardField(w http.ResponseWriter, r *http.Request, key string) (string, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" {
		http.Error(w, "Expected a URL-encoded form", http.StatusUnsupportedMediaType)
		return "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			http.Error(w, "Form too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "Invalid form", http.StatusBadRequest)
		}
		return "", false
	}
	if len(r.PostForm) != 1 || len(r.PostForm[key]) != 1 || strings.TrimSpace(r.PostForm[key][0]) == "" {
		http.Error(w, "Invalid form field", http.StatusBadRequest)
		return "", false
	}
	return r.PostForm[key][0], true
}

func (d *dashboard) serveAdmin(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method + " " + r.URL.Path {
	case "GET /dashboard.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(dashboardCSS)
	case "GET /dashboard.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(dashboardJS)
	case "GET /api/diagnostics":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(d.diagnosticsSnapshot())
	case "GET /api/console/events":
		d.serveConsoleEvents(w, r)
	case "GET /api/lifecycle/status":
		d.serveLifecycle(w, r, "status")
	case "POST /api/lifecycle/start":
		d.serveLifecycle(w, r, "start")
	case "POST /api/lifecycle/stop":
		d.serveLifecycle(w, r, "stop")
	case "POST /api/lifecycle/restart":
		d.serveLifecycle(w, r, "restart")
	case "GET /api/console/history":
		history := d.consoleHistory()
		if history == nil {
			http.Error(w, "Runner not configured", http.StatusServiceUnavailable)
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(history)
	case "POST /api/console/command":
		if d.runner == nil {
			http.Error(w, "Runner not configured", http.StatusServiceUnavailable)
			return true
		}
		command, ok := dashboardField(w, r, "command")
		if !ok {
			return true
		}
		if len(command) > 1024 || strings.ContainsFunc(command, unicode.IsControl) {
			http.Error(w, "Enter one command of at most 1024 bytes", http.StatusBadRequest)
			return true
		}
		if err := d.runner.send(command); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return true
		}
		slog.Info("Dashboard console command sent")
		if r.Header.Get("Accept") == "application/json" {
			w.WriteHeader(http.StatusNoContent)
		} else {
			http.Redirect(w, r, "/console", http.StatusSeeOther)
		}
	case "GET /authorizations", "GET /api/authorizations":
		if d.remembered == nil {
			http.Error(w, "Authorization store not configured", http.StatusServiceUnavailable)
			return true
		}
		entries, err := d.remembered.list()
		if err != nil {
			http.Error(w, "Could not list authorizations", http.StatusServiceUnavailable)
			return true
		}
		if r.URL.Path == "/api/authorizations" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(entries)
		} else {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = dashboardTemplates.ExecuteTemplate(w, "accounts", struct {
				Tab     string
				Entries []rememberedEntry
			}{"accounts", entries})
		}
	case "POST /api/authorizations/revoke", "POST /api/authorizations/revoke-all":
		if d.remembered == nil {
			http.Error(w, "Authorization store not configured", http.StatusServiceUnavailable)
			return true
		}
		id := ""
		bulk := r.URL.Path == "/api/authorizations/revoke-all"
		if bulk {
			confirm, ok := dashboardField(w, r, "confirm")
			if !ok {
				return true
			}
			if confirm != "yes" {
				http.Error(w, "Bulk revocation needs confirmation", http.StatusBadRequest)
				return true
			}
		} else {
			value, ok := dashboardField(w, r, "id")
			if !ok {
				return true
			}
			id = strings.TrimSpace(value)
		}
		if err := d.remembered.revoke(id); err != nil {
			if errors.Is(err, errAuthSelector) {
				http.Error(w, "Invalid account ID or UUID", http.StatusBadRequest)
			} else {
				http.Error(w, "Could not revoke authorization", http.StatusServiceUnavailable)
			}
			return true
		}
		slog.Info("Dashboard authorization revoked", "bulk", bulk)
		http.Redirect(w, r, "/authorizations", http.StatusSeeOther)
	default:
		return false
	}
	return true
}
