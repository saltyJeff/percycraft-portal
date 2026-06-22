package main

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorcon/rcon"
)

const (
	StatusRunning = "Minecraft server is RUNNING"
	StatusStopped = "Minecraft server is STOPPED"
	StatusCrashed = "Minecraft server is CRASHED"
)

type MinecraftManager struct {
	mu         sync.Mutex
	cmd        *exec.Cmd
	startTime  time.Time
	running    bool
	logger     *slog.Logger
	serverPath string
	cfg        *Config

	Events chan string
}

var MCManager = &MinecraftManager{
	logger: slog.With("module", "minecraft"),
	Events: make(chan string, 10),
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

	m.logger.Info("Starting Minecraft server", "javaPath", javaPath, "args", args, "dir", serverPath, "uid", *cfg.ServerPUID, "gid", *cfg.ServerPGID)

	if err := os.MkdirAll(filepath.Join(serverPath, "logs"), 0755); err != nil {
		return fmt.Errorf("failed to create logs directory: %w", err)
	}
	chownFile(filepath.Join(serverPath, "logs"), *cfg.ServerPUID, *cfg.ServerPGID)

	consoleLogPath := filepath.Join(serverPath, "logs", "console.log")
	logFile, err := os.OpenFile(consoleLogPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("failed to open console log: %w", err)
	}
	chownFile(consoleLogPath, *cfg.ServerPUID, *cfg.ServerPGID)

	m.cmd = exec.Command(javaPath, args...)
	m.cmd.Dir = serverPath
	m.cmd.Stdout = logFile
	m.cmd.Stderr = logFile
	m.cmd.Env = append(os.Environ(), "HOME="+serverPath)
	setPlatformSpecificAttrs(m.cmd, *cfg.ServerPUID, *cfg.ServerPGID)

	if err := m.cmd.Start(); err != nil {
		logFile.Close()
		m.cmd = nil
		return fmt.Errorf("failed to start Minecraft server: %w", err)
	}

	_ = os.Remove(filepath.Join(serverPath, "logs", "percycraft-last-crash.log"))

	m.startTime = time.Now()
	m.running = true
	m.broadcastStatus(StatusRunning)

	go func() {
		err := m.cmd.Wait()
		logFile.Close()

		m.mu.Lock()
		m.running = false
		m.cmd = nil
		m.mu.Unlock()

		m.logger.Info("Minecraft server stopped", "error", err)
		if err != nil {
			exitCode := -1
			if exitErr, ok := err.(*exec.ExitError); ok {
				exitCode = exitErr.ExitCode()
			}
			m.broadcastStatus(fmt.Sprintf("%s (%d)", StatusCrashed, exitCode))
			m.appendCrashDetails(err)
		} else {
			m.broadcastStatus(StatusStopped)
		}
	}()

	return nil
}

// Stop gracefully shuts down the Minecraft server.
// It first sends the "stop" command via RCON, then waits up to 10 seconds
// for the process to exit on its own. If it hasn't exited by then, it
// falls back to SIGKILL.
func (m *MinecraftManager) Stop() error {
	m.mu.Lock()
	if !m.running || m.cmd == nil {
		m.mu.Unlock()
		return fmt.Errorf("Minecraft server is not running")
	}
	cmd := m.cmd
	m.mu.Unlock()

	if err := m.RconStop(); err != nil {
		m.logger.Warn("RCON stop failed, process will be force-killed after timeout", "error", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		running := m.running
		m.mu.Unlock()
		if !running {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}

	m.logger.Warn("Server did not exit within 10s after RCON stop; sending SIGKILL")
	_ = cmd.Process.Kill()
	return nil
}

// RconStop sends the "stop" command to the server via RCON.
func (m *MinecraftManager) RconStop() error {
	addr := fmt.Sprintf("127.0.0.1:%d", RCON_PORT)
	conn, err := rcon.Dial(addr, RCON_PASSWORD)
	if err != nil {
		return fmt.Errorf("rcon dial: %w", err)
	}
	defer conn.Close()

	if _, err := conn.Execute("stop"); err != nil {
		return fmt.Errorf("rcon execute: %w", err)
	}
	return nil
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

func (m *MinecraftManager) GetStatusString() string {
	if m.IsRunning() {
		return fmt.Sprintf("%s (Uptime: %s)", StatusRunning, m.GetUptime())
	}
	return StatusStopped
}

func (m *MinecraftManager) broadcastStatus(msg string) {
	select {
	case m.Events <- msg:
	default:
		// Drop if buffer full
	}
}

func getLatestCrashReport(serverPath string) (string, string, error) {
	crashDir := filepath.Join(serverPath, "crash-reports")
	files, err := os.ReadDir(crashDir)
	if err != nil {
		return "", "", err
	}

	var latestFile os.DirEntry
	var latestTime time.Time

	for _, file := range files {
		if file.IsDir() {
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(latestTime) {
			latestTime = info.ModTime()
			latestFile = file
		}
	}

	if latestFile == nil {
		return "", "", fmt.Errorf("no crash reports found")
	}

	if time.Since(latestTime) > 1*time.Minute {
		return "", "", fmt.Errorf("latest crash report is too old")
	}

	path := filepath.Join(crashDir, latestFile.Name())
	content, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}

	return latestFile.Name(), string(content), nil
}

func (m *MinecraftManager) appendCrashDetails(err error) {
	logPath := filepath.Join(m.serverPath, "logs", "percycraft-last-crash.log")
	f, openErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if openErr != nil {
		m.logger.Error("Failed to open crash log file", "error", openErr)
		return
	}
	defer f.Close()

	fmt.Fprintf(f, "=== MINECRAFT SERVER CRASHED / STOPPED WITH ERROR ===\n")
	fmt.Fprintf(f, "Exit Error: %v\n", err)
	fmt.Fprintf(f, "Time: %s\n\n", time.Now().Format(time.RFC3339))

	consoleLogPath := filepath.Join(m.serverPath, "logs", "console.log")
	if consoleBytes, readErr := os.ReadFile(consoleLogPath); readErr == nil && len(consoleBytes) > 0 {
		fmt.Fprintf(f, "--- JVM Console Output (stdout/stderr) ---\n")
		lines := strings.Split(string(consoleBytes), "\n")
		start := 0
		if len(lines) > 100 {
			start = len(lines) - 100
		}
		for i := start; i < len(lines); i++ {
			fmt.Fprintln(f, lines[i])
		}
		fmt.Fprintf(f, "--- End of JVM Console Output ---\n\n")
	}

	if crashName, crashContent, crashErr := getLatestCrashReport(m.serverPath); crashErr == nil {
		fmt.Fprintf(f, "--- Minecraft Crash Report (%s) ---\n", crashName)
		lines := strings.Split(crashContent, "\n")
		limit := 150
		if len(lines) < limit {
			limit = len(lines)
		}
		for i := 0; i < limit; i++ {
			fmt.Fprintln(f, lines[i])
		}
		if len(lines) > limit {
			fmt.Fprintf(f, "... [Truncated %d lines. See crash-reports/%s for full report] ...\n", len(lines)-limit, crashName)
		}
		fmt.Fprintf(f, "--- End of Minecraft Crash Report ---\n\n")
	}
	fmt.Fprintf(f, "=====================================================\n")
	chownFile(logPath, *m.cfg.ServerPUID, *m.cfg.ServerPGID)
}
