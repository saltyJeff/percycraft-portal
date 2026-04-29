package main

import (
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func runUserTUI(ch ssh.Channel, db *sql.DB, username string) {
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
			t.Write([]byte("  connected  - List active users, ports, and connection time\r\n"))
			t.Write([]byte("  add_key    - Add an SSH key for passwordless login\r\n"))
			t.Write([]byte("  exit, quit - Exit the TUI\r\n"))
		case "exit", "quit":
			t.Write([]byte("Goodbye.\r\n"))
			return
		case "connected":
			printUserStats(t)
		case "add_key":
			t.SetPrompt("Enter your public SSH key: ")
			keyStr, err := t.ReadLine()
			t.SetPrompt("user> ")
			if err != nil {
				continue
			}
			keyStr = strings.TrimSpace(keyStr)
			if keyStr == "" {
				t.Write([]byte("Error: Key cannot be empty.\r\n"))
				continue
			}
			_, _, _, _, err = ssh.ParseAuthorizedKey([]byte(keyStr))
			if err != nil {
				t.Write([]byte("Error: Invalid SSH public key format.\r\n"))
				continue
			}
			_, err = db.Exec("UPDATE users SET ssh_key = ? WHERE username = ?", keyStr, username)
			if err != nil {
				t.Write([]byte(fmt.Sprintf("Database error: %v\r\n", err)))
			} else {
				t.Write([]byte("SSH key successfully added! You can now login without a password.\r\n"))
			}
		default:
			t.Write([]byte(fmt.Sprintf("Unknown command: %s. Type 'help' for available commands.\r\n", cmd)))
		}
	}
}
