package main

import (
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/gorcon/rcon"
)

type MinecraftManager struct {
	mu         sync.Mutex
	cmd        *exec.Cmd
	startTime  time.Time
	running    bool
	logger     *slog.Logger
	serverPath string
	cfg        *Config

	statusSubs map[chan string]struct{}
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

	if err := m.cmd.Start(); err != nil {
		return fmt.Errorf("failed to start Minecraft server: %w", err)
	}

	m.startTime = time.Now()
	m.running = true
	m.broadcastStatus("RUNNING")

	go func() {
		err := m.cmd.Wait()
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
			m.broadcastStatus(fmt.Sprintf("CRASHED (%d)", exitCode))
		} else {
			m.broadcastStatus("STOPPED")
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

func (m *MinecraftManager) Subscribe() chan string {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.statusSubs == nil {
		m.statusSubs = make(map[chan string]struct{})
	}

	ch := make(chan string, 10)
	m.statusSubs[ch] = struct{}{}
	return ch
}

func (m *MinecraftManager) Unsubscribe(ch chan string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.statusSubs, ch)
	// We don't close the channel here because the sender might still be broadcasting
	// or the receiver might be in the middle of a select.
	// Actually, closing is fine if we are sure no one will send to it.
	// But broadcastStatus checks the map. So once it's deleted, no one will send.
	// However, a goroutine might be blocked on ch <- msg.
}

func (m *MinecraftManager) broadcastStatus(msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for ch := range m.statusSubs {
		select {
		case ch <- msg:
		default:
			// Buffer full, skip this subscriber
		}
	}
}
