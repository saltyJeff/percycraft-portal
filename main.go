package main

import (
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	var serverPath string
	var external bool
	var lifecycleID string
	flag.StringVar(&lifecycleID, "lifecycle-container", "", "serve lifecycle operations for one full Docker container ID")
	flag.BoolVar(&external, "external-backend", false, "run the SSH portal with a separately managed Paper server")
	flag.StringVar(&serverPath, "server-path", "", "Path to server directory")
	flag.Parse()

	if lifecycleID != "" {
		if external || serverPath != "" {
			slog.Error("--lifecycle-container cannot be combined with portal modes")
			os.Exit(1)
		}
		if err := runLifecycleHost(os.Getenv("LIFECYCLE_SOCKET"), os.Getenv("LIFECYCLE_TOKEN_FILE"), lifecycleID); err != nil {
			slog.Error("Lifecycle host failed", "error", err)
			os.Exit(1)
		}
		return
	}

	if external {
		if serverPath != "" {
			slog.Error("--server-path cannot be used with --external-backend")
			os.Exit(1)
		}
		if err := runExternalBackend(); err != nil {
			slog.Error("External backend portal failed", "error", err)
			os.Exit(1)
		}
		return
	}

	if serverPath == "" {
		slog.Error("--server-path is required")
		os.Exit(1)
	}

	cfg, err := CheckPrerequisites(serverPath)
	if err != nil {
		slog.Error("Prerequisite checks failed. Exiting.", "error", err)
		os.Exit(1)
	}

	if err := MCManager.Start(serverPath, cfg); err != nil {
		slog.Error("Failed to start Minecraft server", "error", err)
		os.Exit(1)
	}
	defer MCManager.Stop()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		slog.Info("Termination signal received. Shutting down Minecraft server...")
		MCManager.Stop()
		os.Exit(0)
	}()

	go func() {
		for event := range MCManager.Events {
			BroadcastMsg("[Status] " + event)
		}
	}()

	StartHTTPServer(serverPath)

	if err := StartSSHServer(cfg, serverPath); err != nil {
		slog.Error("SSH server failed", "error", err)
		os.Exit(1)
	}
}
