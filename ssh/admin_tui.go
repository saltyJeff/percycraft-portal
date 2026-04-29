package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/gorcon/rcon"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func runAdminTUI(ch ssh.Channel, db *sql.DB) {
	t := term.NewTerminal(ch, "admin> ")
	t.Write([]byte("--- Percycraft Portal Admin TUI ---\r\n"))
	t.Write([]byte("Type 'help' for available commands.\r\n"))

	for {
		line, err := t.ReadLine()
		if err != nil {
			if err != io.EOF {
				slog.Error("Admin TUI error", "error", err)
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
			t.Write([]byte("  connected   - List connected users, ports, and connection time\r\n"))
			t.Write([]byte("  users       - List all registered users, enrollment IPs, and SSH key status\r\n"))
			t.Write([]byte("  kick <user> - Terminate SSH connection and delete enrollment for a user\r\n"))
			t.Write([]byte("  ban <user>  - Kick user and ban their enrollment IP\r\n"))
			t.Write([]byte("  unban <user>- Unban the specified user's IP\r\n"))
			t.Write([]byte("  stop        - Stop the Minecraft server\r\n"))
			t.Write([]byte("  start       - Start the Minecraft server\r\n"))
			t.Write([]byte("  restart     - Restart the Minecraft server\r\n"))
			t.Write([]byte("  console     - Connect to the Minecraft server via RCON\r\n"))
			t.Write([]byte("  logs        - Paginate the server's logs\r\n"))
			t.Write([]byte("  exit, quit  - Exit the TUI\r\n"))

		case "exit", "quit":
			t.Write([]byte("Goodbye.\r\n"))
			return

		case "connected":
			printUserStats(t)

		case "users":
			handleUsersCommand(t, db)

		case "kick":
			handleKickCommand(t, db, parts)

		case "ban":
			handleBanCommand(t, db, parts)

		case "unban":
			handleUnbanCommand(t, db, parts)

		case "stop":
			if err := MCManager.Stop(); err != nil {
				t.Write([]byte(fmt.Sprintf("Error stopping server: %v\r\n", err)))
			} else {
				t.Write([]byte("Minecraft server stopped.\r\n"))
			}

		case "start":
			mServerPath := MCManager.serverPath
			mCfg := MCManager.cfg
			if mServerPath == "" || mCfg == nil {
				t.Write([]byte("Server configuration missing. Cannot start.\r\n"))
			} else {
				if err := MCManager.Start(mServerPath, mCfg); err != nil {
					t.Write([]byte(fmt.Sprintf("Error starting server: %v\r\n", err)))
				} else {
					t.Write([]byte("Minecraft server starting...\r\n"))
				}
			}

		case "restart":
			if err := MCManager.Restart(); err != nil {
				t.Write([]byte(fmt.Sprintf("Error restarting server: %v\r\n", err)))
			} else {
				t.Write([]byte("Minecraft server restarted.\r\n"))
			}

		case "console":
			if !MCManager.IsRunning() {
				t.Write([]byte("Minecraft server is not running.\r\n"))
				continue
			}
			runRconConsole(t)

		case "logs":
			paginateLogs(ch, t, MCManager.serverPath)

		default:
			t.Write([]byte(fmt.Sprintf("Unknown command: %s. Type 'help' for available commands.\r\n", cmd)))
		}
	}
}

func handleUsersCommand(t *term.Terminal, db *sql.DB) {
	rows, err := db.Query("SELECT username, enrollment_ip, ssh_key FROM users")
	if err != nil {
		t.Write([]byte(fmt.Sprintf("Database error: %v\r\n", err)))
		return
	}
	defer rows.Close()

	t.Write([]byte(fmt.Sprintf("%-15s %-10s %-20s %-10s\r\n", "USERNAME", "CONNECTED", "ENROLLMENT IP", "SSH KEY")))
	t.Write([]byte(strings.Repeat("-", 60) + "\r\n"))

	activeUsers := make(map[string]bool)
	for _, stat := range tracker.GetUserStats() {
		activeUsers[stat.Username] = true
	}

	for rows.Next() {
		var username string
		var ip sql.NullString
		var sshKey sql.NullString

		if err := rows.Scan(&username, &ip, &sshKey); err != nil {
			continue
		}

		connected := "No"
		if activeUsers[username] {
			connected = "Yes"
		}

		ipStr := "Unknown"
		if ip.Valid && ip.String != "" {
			ipStr = ip.String
		}

		hasKey := "No"
		if sshKey.Valid && sshKey.String != "" {
			hasKey = "Yes"
		}

		t.Write([]byte(fmt.Sprintf("%-15s %-10s %-20s %-10s\r\n", username, connected, ipStr, hasKey)))
	}
}

func handleKickCommand(t *term.Terminal, db *sql.DB, parts []string) {
	if len(parts) < 2 {
		t.Write([]byte("Usage: kick <username>\r\n"))
		return
	}
	username := parts[1]

	kicked := tracker.KickUser(username)

	res, err := db.Exec("DELETE FROM users WHERE username = ?", username)
	rowsAffected, _ := res.RowsAffected()

	if kicked || (err == nil && rowsAffected > 0) {
		t.Write([]byte(fmt.Sprintf("Kicked user %s and deleted enrollment.\r\n", username)))
	} else {
		t.Write([]byte(fmt.Sprintf("User not found: %s\r\n", username)))
	}
}

func handleBanCommand(t *term.Terminal, db *sql.DB, parts []string) {
	if len(parts) < 2 {
		t.Write([]byte("Usage: ban <username>\r\n"))
		return
	}
	username := parts[1]

	var ip sql.NullString
	err := db.QueryRow("SELECT enrollment_ip FROM users WHERE username = ?", username).Scan(&ip)

	kicked := tracker.KickUser(username)
	res, delErr := db.Exec("DELETE FROM users WHERE username = ?", username)
	rowsAffected, _ := res.RowsAffected()

	if err == sql.ErrNoRows && !kicked && (delErr != nil || rowsAffected == 0) {
		t.Write([]byte(fmt.Sprintf("User not found: %s\r\n", username)))
		return
	}

	if ip.Valid && ip.String != "" {
		_, err := db.Exec("INSERT OR REPLACE INTO banned_ips (ip, username) VALUES (?, ?)", ip.String, username)
		if err != nil {
			t.Write([]byte(fmt.Sprintf("Error banning IP: %v\r\n", err)))
		} else {
			t.Write([]byte(fmt.Sprintf("Kicked user %s, deleted enrollment, and banned IP %s.\r\n", username, ip.String)))
		}
	} else {
		t.Write([]byte(fmt.Sprintf("Kicked user %s and deleted enrollment, but no IP was recorded to ban.\r\n", username)))
	}
}

func handleUnbanCommand(t *term.Terminal, db *sql.DB, parts []string) {
	if len(parts) < 2 {
		t.Write([]byte("Usage: unban <username>\r\n"))
		return
	}
	username := parts[1]

	// This implies we need the IP to unban. Wait, "unban <user>"
	// The problem is we deleted the user and only saved the IP in banned_ips. We don't have the username mapping in banned_ips!
	// If the user was deleted, we can't look up their IP from `users` table anymore.
	// We might need to store username in banned_ips, or ask for "unban <ip>".
	// The README says "unban <user>: Unbans the specified user and their associated IP."
	// Let's modify banned_ips to include username: `ip TEXT PRIMARY KEY, username TEXT`
	// Actually, let me just unban by username from the banned_ips table!

	res, err := db.Exec("DELETE FROM banned_ips WHERE username = ?", username)
	if err != nil {
		t.Write([]byte(fmt.Sprintf("Error unbanning: %v\r\n", err)))
		return
	}

	rowsAffected, _ := res.RowsAffected()
	if rowsAffected > 0 {
		t.Write([]byte(fmt.Sprintf("Unbanned user %s's IP.\r\n", username)))
	} else {
		t.Write([]byte(fmt.Sprintf("No ban found for user: %s\r\n", username)))
	}
}

func runRconConsole(t *term.Terminal) {
	t.Write([]byte("Connecting to Minecraft RCON...\r\n"))
	addr := fmt.Sprintf("127.0.0.1:%d", RCON_PORT)
	conn, err := rcon.Dial(addr, RCON_PASSWORD)
	if err != nil {
		t.Write([]byte(fmt.Sprintf("Failed to connect to RCON: %v\r\n", err)))
		return
	}
	defer conn.Close()

	t.Write([]byte("Connected to RCON. Type 'exit' or 'quit' to leave RCON console.\r\n"))
	t.SetPrompt("rcon> ")
	defer t.SetPrompt("admin> ")

	for {
		line, err := t.ReadLine()
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.ToLower(line) == "exit" || strings.ToLower(line) == "quit" {
			t.Write([]byte("Leaving RCON console.\r\n"))
			return
		}

		response, err := conn.Execute(line)
		if err != nil {
			t.Write([]byte(fmt.Sprintf("RCON Error: %v\r\n", err)))
		} else {
			lines := strings.Split(response, "\n")
			for _, l := range lines {
				t.Write([]byte(l + "\r\n"))
			}
		}
	}
}

func paginateLogs(ch ssh.Channel, t *term.Terminal, serverPath string) {
	logPath := filepath.Join(serverPath, "logs", "latest.log")
	file, err := os.Open(logPath)
	if err != nil {
		t.Write([]byte(fmt.Sprintf("Error opening log file: %v\r\n", err)))
		return
	}
	defer file.Close()

	var lines []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Write([]byte(fmt.Sprintf("Error reading log file: %v\r\n", err)))
		return
	}

	if len(lines) == 0 {
		t.Write([]byte("Log file is empty.\r\n"))
		return
	}

	pageSize := 20
	currentLine := 0

	printPage := func() {
		t.Write([]byte(fmt.Sprintf("\r\n--- Minecraft Server Logs (Lines %d-%d of %d) ---\r\n", currentLine+1, currentLine+pageSize, len(lines))))
		end := currentLine + pageSize
		if end > len(lines) {
			end = len(lines)
		}

		for i := currentLine; i < end; i++ {
			t.Write([]byte(lines[i] + "\r\n"))
		}

		if end >= len(lines) {
			t.Write([]byte("--- End of logs. Press 'q' to quit, PGUP/PGDN to scroll. ---\r\n"))
		} else {
			t.Write([]byte("--- Press SPACE/PGDN for next page, PGUP for previous, 'q' to quit ---\r\n"))
		}
	}

	printPage()

	buf := make([]byte, 32)
	for {
		n, err := ch.Read(buf)
		if err != nil {
			return
		}
		seq := string(buf[:n])

		if strings.Contains(seq, "q") || strings.Contains(seq, "Q") || strings.Contains(seq, "\x03") {
			t.Write([]byte("\r\n"))
			break
		}

		if strings.Contains(seq, "\x1b[5~") { // Page Up
			currentLine -= pageSize
			if currentLine < 0 {
				currentLine = 0
			}
			printPage()
		} else if strings.Contains(seq, "\x1b[6~") || seq == " " { // Page Down or Space
			if currentLine+pageSize < len(lines) {
				currentLine += pageSize
				printPage()
			}
		} else if strings.Contains(seq, "\x1b[A") || strings.Contains(seq, "\x1bOA") { // Arrow Up
			currentLine -= 1
			if currentLine < 0 {
				currentLine = 0
			}
			printPage()
		} else if strings.Contains(seq, "\x1b[B") || strings.Contains(seq, "\x1bOB") || seq == "\r" || seq == "\n" { // Arrow Down
			if currentLine+1 < len(lines) {
				currentLine += 1
				printPage()
			}
		}
	}
}
