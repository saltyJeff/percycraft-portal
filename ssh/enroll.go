package main

import (
	"database/sql"
	"fmt"
	"log/slog"
	"net"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func runEnrollFlow(ch ssh.Channel, db *sql.DB, bcryptCost int, remoteAddr net.Addr, adminUser string) {
	logger := slog.With("module", "enrollment")
	logger.Info("Starting enrollment session")

	t := term.NewTerminal(ch, "")

	remoteIP := remoteAddr.String()
	if ip, _, err := net.SplitHostPort(remoteIP); err == nil {
		remoteIP = ip
	}

	// Check if banned
	var banned int
	err := db.QueryRow("SELECT COUNT(*) FROM banned_ips WHERE ip = ?", remoteIP).Scan(&banned)
	if err == nil && banned > 0 {
		logger.Warn("Enrollment rejected: IP is banned", "ip", remoteIP)
		t.Write([]byte("\r\nRejected: Your IP is banned from enrolling.\r\n"))
		return
	}

	t.Write([]byte("--- Percycraft Portal User Enrollment ---\r\n"))

	t.SetPrompt("Enter desired username: ")
	username, err := t.ReadLine()
	if err != nil {
		logger.Error("Failed to read username input", "error", err)
		return
	}
	username = strings.TrimSpace(username)

	password, err := t.ReadPassword("Enter desired password: ")
	if err != nil {
		logger.Error("Failed to read password input", "error", err)
		return
	}
	password = strings.TrimSpace(password)

	if username == "" || password == "" {
		logger.Warn("Enrollment failed: Empty username or password")
		t.Write([]byte("\r\nError: Username and password cannot be empty.\r\n"))
		return
	}

	if username == adminUser || username == "enroll" || username == "admin" {
		logger.Warn("Enrollment rejected: Username not allowed", "username", username)
		t.Write([]byte("\r\nRejected: This username is reserved.\r\n"))
		return
	}

	// Check duplicate in DB
	var exists int
	err = db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", username).Scan(&exists)
	if err != nil {
		logger.Error("Database query failed during duplicate check", "error", err)
		t.Write([]byte(fmt.Sprintf("\r\nDatabase error: %v\r\n", err)))
		return
	}

	if exists > 0 {
		logger.Warn("Enrollment rejected: Username already taken", "username", username)
		t.Write([]byte("\r\nRejected: Username already taken.\r\n"))
		return
	}

	// Hash password
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		logger.Error("Bcrypt hashing failed", "error", err)
		t.Write([]byte(fmt.Sprintf("\r\nBcrypt error: %v\r\n", err)))
		return
	}

	// Insert
	_, err = db.Exec("INSERT INTO users (username, password_hash, enrollment_ip) VALUES (?, ?, ?)", username, string(hash), remoteIP)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			logger.Warn("Enrollment rejected: Username already taken", "username", username)
			t.Write([]byte("\r\nRejected: Username already taken.\r\n"))
			return
		}
		logger.Error("Database insert failed", "error", err)
		t.Write([]byte(fmt.Sprintf("\r\nDatabase error: %v\r\n", err)))
		return
	}

	logger.Info("User enrolled successfully", "username", username)
	t.Write([]byte("\r\nSuccess: Enrollment complete!\r\n"))
}
