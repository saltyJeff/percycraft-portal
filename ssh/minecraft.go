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
	mu         sync.Mutex
	cmd        *exec.Cmd
	startTime  time.Time
	running    bool
	logger     *slog.Logger
	serverPath string
	cfg        *Config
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

	m.serverPath = serverPath
	m.cfg = cfg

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

func (m *MinecraftManager) Stop() error {
	m.mu.Lock()
	if !m.running || m.cmd == nil {
		m.mu.Unlock()
		return fmt.Errorf("Minecraft server is not running")
	}

	cmd := m.cmd
	m.mu.Unlock()

	if err := cmd.Process.Kill(); err != nil {
		return fmt.Errorf("failed to kill Minecraft server process: %w", err)
	}

	// Wait for the goroutine to clean up and set running to false
	for i := 0; i < 20; i++ {
		m.mu.Lock()
		if !m.running {
			m.mu.Unlock()
			return nil
		}
		m.mu.Unlock()
		time.Sleep(250 * time.Millisecond)
	}

	return fmt.Errorf("timeout waiting for Minecraft server to stop")
}

func (m *MinecraftManager) Restart() error {
	if m.IsRunning() {
		if err := m.Stop(); err != nil {
			return err
		}
	}

	m.mu.Lock()
	serverPath := m.serverPath
	cfg := m.cfg
	m.mu.Unlock()

	if serverPath == "" || cfg == nil {
		return fmt.Errorf("server path or config not stored, cannot restart")
	}

	return m.Start(serverPath, cfg)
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

