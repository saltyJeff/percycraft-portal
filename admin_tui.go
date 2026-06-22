package main

import (
	"bufio"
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

func runAdminTUI(connID string, ch ssh.Channel) {
	t := term.NewTerminal(ch, "admin> ")

	fmt.Fprint(t, "--- Percycraft Portal Admin TUI ---\r\n")
	fmt.Fprint(t, "Type 'help' for available commands.\r\n")

	done := make(chan struct{})
	defer close(done)

	handleTUINotifications(t, GetConnection(connID), done)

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
			fmt.Fprint(t, "Available commands:\r\n")
			fmt.Fprint(t, "  status      - Show current server status and uptime\r\n")
			fmt.Fprint(t, "  stop        - Stop the Minecraft server\r\n")
			fmt.Fprint(t, "  start       - Start the Minecraft server\r\n")
			fmt.Fprint(t, "  restart     - Restart the Minecraft server\r\n")
			fmt.Fprint(t, "  console     - Connect to the Minecraft server via RCON\r\n")
			fmt.Fprint(t, "  logs        - Paginate the server's logs\r\n")
			fmt.Fprint(t, "  exit, quit  - Exit the TUI\r\n")

		case "exit", "quit":
			fmt.Fprint(t, "Goodbye.\r\n")
			return

		case "status":
			fmt.Fprintf(t, "%s\r\n", MCManager.GetStatusString())

		case "stop":
			if err := MCManager.Stop(); err != nil {
				fmt.Fprintf(t, "Error stopping server: %v\r\n", err)
			} else {
				fmt.Fprint(t, "Minecraft server stopped.\r\n")
			}

		case "start":
			mServerPath := MCManager.serverPath
			mCfg := MCManager.cfg
			if mServerPath == "" || mCfg == nil {
				fmt.Fprint(t, "Server configuration missing. Cannot start.\r\n")
			} else {
				if err := MCManager.Start(mServerPath, mCfg); err != nil {
					fmt.Fprintf(t, "Error starting server: %v\r\n", err)
				} else {
					fmt.Fprint(t, "Minecraft server starting...\r\n")
				}
			}

		case "restart":
			if err := MCManager.Restart(); err != nil {
				fmt.Fprintf(t, "Error restarting server: %v\r\n", err)
			} else {
				fmt.Fprint(t, "Minecraft server restarted.\r\n")
			}

		case "console":
			if !MCManager.IsRunning() {
				fmt.Fprint(t, "Minecraft server is not running.\r\n")
				continue
			}
			runRconConsole(t)

		case "logs":
			paginateLogs(ch, t, MCManager.serverPath)

		default:
			fmt.Fprintf(t, "Unknown command: %s. Type 'help' for available commands.\r\n", cmd)
		}
	}
}

func runRconConsole(t *term.Terminal) {
	fmt.Fprint(t, "Connecting to Minecraft RCON...\r\n")
	addr := fmt.Sprintf("127.0.0.1:%d", RCON_PORT)
	conn, err := rcon.Dial(addr, RCON_PASSWORD)
	if err != nil {
		fmt.Fprintf(t, "Failed to connect to RCON: %v\r\n", err)
		return
	}
	defer conn.Close()

	fmt.Fprint(t, "Connected to RCON. Type 'exit' or 'quit' to leave RCON console.\r\n")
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
			fmt.Fprint(t, "Leaving RCON console.\r\n")
			return
		}

		response, err := conn.Execute(line)
		if err != nil {
			fmt.Fprintf(t, "RCON Error: %v\r\n", err)
		} else {
			lines := strings.Split(response, "\n")
			for _, l := range lines {
				translated := TranslateMinecraftColors(l)
				fmt.Fprintf(t, "%s\r\n", translated)
			}
		}
	}
}

func paginateLogs(ch ssh.Channel, t *term.Terminal, serverPath string) {
	logPath := filepath.Join(serverPath, "logs", "latest.log")
	crashLogPath := filepath.Join(serverPath, "logs", "percycraft-last-crash.log")

	var lines []string

	// Read standard latest.log
	file, err := os.Open(logPath)
	if err == nil {
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
		}
		file.Close()
	}

	// Read percycraft-last-crash.log if it exists and combine it in memory
	if crashFile, err := os.Open(crashLogPath); err == nil {
		if len(lines) > 0 {
			lines = append(lines, "") // Add an empty line separator
		}
		scanner := bufio.NewScanner(crashFile)
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
		}
		crashFile.Close()
	}

	if len(lines) == 0 {
		fmt.Fprint(t, "Log file is empty or could not be opened.\r\n")
		return
	}

	pageSize := 20
	currentLine := 0

	printPage := func() {
		fmt.Fprintf(t, "\r\n--- Minecraft Server Logs (Lines %d-%d of %d) ---\r\n", currentLine+1, currentLine+pageSize, len(lines))
		end := currentLine + pageSize
		if end > len(lines) {
			end = len(lines)
		}

		for i := currentLine; i < end; i++ {
			translated := TranslateMinecraftColors(lines[i])
			fmt.Fprintf(t, "%s\r\n", translated)
		}

		if end >= len(lines) {
			fmt.Fprint(t, "--- End of logs. Press 'q' to quit, PGUP/PGDN to scroll. ---\r\n")
		} else {
			fmt.Fprint(t, "--- Press SPACE/PGDN for next page, PGUP for previous, 'q' to quit ---\r\n")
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
			fmt.Fprint(t, "\r\n")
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
