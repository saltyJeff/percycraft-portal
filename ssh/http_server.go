package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"golang.org/x/net/webdav"
)

// StartHTTPServer starts the HTTP server on HTTP_PORT.
func StartHTTPServer(serverPath string) {
	go func() {
		wdHandler := &webdav.Handler{
			Prefix:     "/webdav",
			FileSystem: webdav.Dir(serverPath),
			LockSystem: webdav.NewMemLS(),
		}

		http.HandleFunc("/webdav/", func(w http.ResponseWriter, r *http.Request) {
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

		slog.Info("HTTP server listening", "port", HTTP_PORT)
		addr := fmt.Sprintf(":%d", HTTP_PORT)
		if err := http.ListenAndServe(addr, nil); err != nil {
			slog.Error("HTTP server failed", "error", err)
		}
	}()
}
