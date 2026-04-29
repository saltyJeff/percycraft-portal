package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"

	"golang.org/x/net/webdav"
)

//go:embed static/*
var staticFiles embed.FS

// StartHTTPServer starts the HTTP server on HTTP_PORT.
func StartHTTPServer(serverPath string) {
	go func() {
		wdHandler := &webdav.Handler{
			Prefix:     "/webdav",
			FileSystem: webdav.Dir(serverPath),
			LockSystem: webdav.NewMemLS(),
		}

		http.HandleFunc("/webdav/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "OPTIONS, GET, HEAD, POST, PUT, DELETE, TRACE, COPY, MOVE, MKCOL, PROPFIND, PROPPATCH, LOCK, UNLOCK")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Depth, Destination, Overwrite, Timeout, X-Requested-With, If")

			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusOK)
				return
			}
			wdHandler.ServeHTTP(w, r)
		})
		http.HandleFunc("/minecraft-tunnels", func(w http.ResponseWriter, r *http.Request) {
			stats := tracker.GetUserStats()
			resp := make(map[string]int)
			for _, stat := range stats {
				if len(stat.Ports) > 0 {
					resp[stat.Username] = stat.Ports[0]
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(resp)
		})

		subFS, err := fs.Sub(staticFiles, "static")
		if err != nil {
			slog.Error("Failed to create static filesystem", "error", err)
			return
		}
		http.Handle("/", http.FileServer(http.FS(subFS)))

		slog.Info("HTTP server listening", "port", HTTP_PORT)
		addr := fmt.Sprintf(":%d", HTTP_PORT)
		if err := http.ListenAndServe(addr, nil); err != nil {
			slog.Error("HTTP server failed", "error", err)
		}
	}()
}
