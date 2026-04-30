package main

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func runPlayerTUI(connID string, ch ssh.Channel, sshPort string) {
	t := term.NewTerminal(ch, "player> ")

	fmt.Fprint(t, "Welcome to Percycraft SSH Portal\r\n")
	fmt.Fprintf(t, "%s\r\n", MCManager.GetStatusString())

	fmt.Fprint(t, "Session active for port forwarding.\r\n")
	fmt.Fprint(t, "-----------------------------------------------------------------\r\n")
	fmt.Fprint(t, "Waiting for you to open a port forward...\r\n")
	fmt.Fprint(t, "If you didn't run this session with -L, make sure to exit and do so.\r\n")
	fmt.Fprintf(t, "Command: ssh -L %d:localhost:%d %s@<this-ip> -p %s\r\n", MINECRAFT_PORT, MINECRAFT_PORT, RolePlayer, sshPort)
	fmt.Fprint(t, "Then point your Minecraft client to 'localhost'.\r\n")
	fmt.Fprint(t, "Type 'status' for server status or 'exit' to disconnect.\r\n")
	fmt.Fprint(t, "-----------------------------------------------------------------\r\n")

	done := make(chan struct{})
	defer close(done)

	handleTUINotifications(t, GetConnection(connID), done)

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
			fmt.Fprint(t, "Goodbye.\r\n")
			return

		case "status":
			fmt.Fprintf(t, "%s\r\n", MCManager.GetStatusString())

		case "help":
			fmt.Fprint(t, "Available commands:\r\n")
			fmt.Fprint(t, "  status      - Show current server status and uptime\r\n")
			fmt.Fprint(t, "  exit, quit  - Exit the TUI\r\n")

		default:
			fmt.Fprintf(t, "Unknown command: %s. Type 'help' for available commands.\r\n", cmd)
		}
	}
}
