package main

import (
	"flag"
	"log/slog"
	"os"
)

func main() {
	var external bool
	var lifecycleID string
	flag.StringVar(&lifecycleID, "lifecycle-container", "", "serve lifecycle operations for one full Docker container ID")
	flag.BoolVar(&external, "external-backend", true, "run the SSH/Minecraft portal with a separately managed Paper server")
	flag.Parse()

	if lifecycleID != "" {
		if err := runLifecycleHost(os.Getenv("LIFECYCLE_SOCKET"), os.Getenv("LIFECYCLE_TOKEN_FILE"), lifecycleID); err != nil {
			slog.Error("Lifecycle host failed", "error", err)
			os.Exit(1)
		}
		return
	}

	if !external {
		slog.Error("legacy --server-path mode has been removed")
		os.Exit(1)
	}
	if err := runExternalBackend(); err != nil {
		slog.Error("Portal failed", "error", err)
		os.Exit(1)
	}
}
