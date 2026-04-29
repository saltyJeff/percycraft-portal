package main

import (
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type MinecraftManager struct {
	mu        sync.Mutex
	cmd       *exec.Cmd
	startTime time.Time
	running   bool
	logger    *slog.Logger
}

var MCManager = &MinecraftManager{
	logger: slog.With("module", "minecraft"),
}

func (m *MinecraftManager) Start(serverPath string, cfg *Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.running {
		return fmt.Errorf("Minecraft server is already running")
	}

	javaPath := cfg.JavaPath
	if javaPath == "" {
		var err error
		javaPath, err = exec.LookPath("java")
		if err != nil {
			return fmt.Errorf("java not found in PATH: %w", err)
		}
	}

	var args []string
	if strings.TrimSpace(cfg.JavaArgs) != "" {
		args = append(args, strings.Fields(cfg.JavaArgs)...)
	}
	args = append(args, "-jar", "minecraft.jar", "nogui")

	m.logger.Info("Starting Minecraft server", "javaPath", javaPath, "args", args, "dir", serverPath)

	m.cmd = exec.Command(javaPath, args...)
	m.cmd.Dir = serverPath

	// Start the process
	if err := m.cmd.Start(); err != nil {
		return fmt.Errorf("failed to start Minecraft server: %w", err)
	}

	m.startTime = time.Now()
	m.running = true

	// Broadcast that the server is UP
	tracker.Broadcast("Minecraft server is UP (Uptime: 0s)\n")

	// Monitor the process in a separate goroutine
	go func() {
		err := m.cmd.Wait()
		m.mu.Lock()
		m.running = false
		m.cmd = nil
		m.mu.Unlock()

		m.logger.Info("Minecraft server stopped", "error", err)
		tracker.Broadcast("Minecraft server is CLOSED\n")
	}()

	return nil
}

func (m *MinecraftManager) GetUptime() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.running {
		return "0s"
	}
	return time.Since(m.startTime).Round(time.Second).String()
}

func (m *MinecraftManager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}
