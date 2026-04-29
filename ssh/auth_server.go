package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

// StartAuthServer starts the unencrypted HTTP server on AUTH_PORT.
func StartAuthServer() {
	go func() {
		http.HandleFunc("/logged-in", func(w http.ResponseWriter, r *http.Request) {
			stats := tracker.GetUserStats()
			resp := make(map[string]int)
			for _, stat := range stats {
				if len(stat.Ports) > 0 {
					resp[stat.Username] = stat.Ports[0]
				} else {
					resp[stat.Username] = 0
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(resp)
		})

		slog.Info("HTTP Auth server listening", "port", AUTH_PORT)
		addr := fmt.Sprintf(":%d", AUTH_PORT)
		if err := http.ListenAndServe(addr, nil); err != nil {
			slog.Error("HTTP server failed", "error", err)
		}
	}()
}
