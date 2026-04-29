package main

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func runUserTUI(ch ssh.Channel) {
	t := term.NewTerminal(ch, "user> ")
	t.Write([]byte("--- Percycraft Portal User TUI ---\r\n"))
	t.Write([]byte("Type 'help' for available commands.\r\n"))

	for {
		line, err := t.ReadLine()
		if err != nil {
			if err != io.EOF {
				slog.Error("User TUI error", "error", err)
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
		case "help":
			t.Write([]byte("Available commands:\r\n"))
			t.Write([]byte("  users - List active users, ports, and connection time\r\n"))
			t.Write([]byte("  exit, quit - Exit the TUI\r\n"))
		case "exit", "quit":
			t.Write([]byte("Goodbye.\r\n"))
			return
		case "users":
			printUserStats(t)
		default:
			t.Write([]byte(fmt.Sprintf("Unknown command: %s. Type 'help' for available commands.\r\n", cmd)))
		}
	}
}
