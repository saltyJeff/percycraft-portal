package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func runEnrollFlow(ch ssh.Channel, db *sql.DB, bcryptCost int) {
	scanner := bufio.NewScanner(ch)

	ch.Write([]byte("--- Percycraft Portal User Enrollment ---\r\n"))

	ch.Write([]byte("Enter desired username: "))
	if !scanner.Scan() {
		return
	}
	username := strings.TrimSpace(scanner.Text())

	ch.Write([]byte("Enter desired password: "))
	if !scanner.Scan() {
		return
	}
	password := strings.TrimSpace(scanner.Text())

	if username == "" || password == "" {
		ch.Write([]byte("\r\nError: Username and password cannot be empty.\r\n"))
		return
	}

	// Check duplicate in DB
	var exists int
	err := db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", username).Scan(&exists)
	if err != nil {
		ch.Write([]byte(fmt.Sprintf("\r\nDatabase error: %v\r\n", err)))
		return
	}

	if exists > 0 {
		ch.Write([]byte("\r\nRejected: Username already taken.\r\n"))
		return
	}

	// Hash password
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		ch.Write([]byte(fmt.Sprintf("\r\nBcrypt error: %v\r\n", err)))
		return
	}

	// Insert
	_, err = db.Exec("INSERT INTO users (username, password_hash) VALUES (?, ?)", username, string(hash))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			ch.Write([]byte("\r\nRejected: Username already taken.\r\n"))
			return
		}
		ch.Write([]byte(fmt.Sprintf("\r\nDatabase error: %v\r\n", err)))
		return
	}

	ch.Write([]byte("\r\nSuccess: Enrollment complete!\r\n"))
}
