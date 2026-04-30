package main

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func runPlayerTUI(connID string, ch ssh.Channel, username string, sshPort string) {
	t := term.NewTerminal(ch, "player> ")

	t.Write([]byte("Welcome to Percycraft SSH Portal\r\n"))

	if MCManager.IsRunning() {
		t.Write([]byte(fmt.Sprintf("%s (Uptime: %s)\r\n", StatusRunning, MCManager.GetUptime())))
	} else {
		t.Write([]byte(StatusStopped + "\r\n"))
	}

	t.Write([]byte("Session active for port forwarding.\r\n"))
	t.Write([]byte("-----------------------------------------------------------------\r\n"))
	t.Write([]byte("Waiting for you to open a port forward...\r\n"))
	t.Write([]byte("If you didn't run this session with -L, make sure to exit and do so.\r\n"))
	t.Write([]byte(fmt.Sprintf("Command: ssh -L %d:localhost:%d %s@<this-ip> -p %s\r\n", MINECRAFT_PORT, MINECRAFT_PORT, username, sshPort)))
	t.Write([]byte("Then point your Minecraft client to 'localhost'.\r\n"))
	t.Write([]byte("Type 'status' for server status or 'exit' to disconnect.\r\n"))
	t.Write([]byte("-----------------------------------------------------------------\r\n"))

	done := make(chan struct{})
	defer close(done)

	connObj := GetConnection(connID)
	if connObj != nil {
		go func() {
			for {
				select {
				case msg, ok := <-connObj.WriteCh:
					if !ok {
						return
					}
					t.Write([]byte(fmt.Sprintf("\r\n%s\r\n", msg)))
				case <-done:
					return
				}
			}
		}()
	}

	for {
		line, err := t.ReadLine()
		if err != nil {
			if err != io.EOF {
				slog.Error("Player TUI error", "error", err)
			}
			return
		}

		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		parts := strings.Fields(line)
		cmd := strings.ToLower(parts[0])

		switch cmd {
		case "exit", "quit":
			t.Write([]byte("Goodbye.\r\n"))
			return

		case "status":
			if MCManager.IsRunning() {
				t.Write([]byte(fmt.Sprintf("%s (Uptime: %s)\r\n", StatusRunning, MCManager.GetUptime())))
			} else {
				t.Write([]byte(StatusStopped + "\r\n"))
			}

		case "help":
			t.Write([]byte("Available commands:\r\n"))
			t.Write([]byte("  status      - Show current server status and uptime\r\n"))
			t.Write([]byte("  exit, quit  - Exit the TUI\r\n"))

		default:
			t.Write([]byte(fmt.Sprintf("Unknown command: %s. Type 'help' for available commands.\r\n", cmd)))
		}
	}
}
