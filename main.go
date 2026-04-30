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
	flag.StringVar(&serverPath, "server-path", "", "Path to server directory")
	flag.Parse()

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
			msg := "[Status] " + event
			ForEachConnection(func(conn *Connection) {
				select {
				case conn.WriteCh <- msg:
				default:
				}
			})
		}
	}()

	StartHTTPServer(serverPath)

	if err := StartSSHServer(cfg, serverPath); err != nil {
		slog.Error("SSH server failed", "error", err)
		os.Exit(1)
	}
}
