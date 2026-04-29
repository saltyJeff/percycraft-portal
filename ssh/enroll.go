package main

import (
	"database/sql"
	"fmt"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func runEnrollFlow(ch ssh.Channel, db *sql.DB, bcryptCost int) {
	t := term.NewTerminal(ch, "")

	t.Write([]byte("--- Percycraft Portal User Enrollment ---\r\n"))

	t.SetPrompt("Enter desired username: ")
	username, err := t.ReadLine()
	if err != nil {
		return
	}
	username = strings.TrimSpace(username)

	password, err := t.ReadPassword("Enter desired password: ")
	if err != nil {
		return
	}
	password = strings.TrimSpace(password)

	if username == "" || password == "" {
		t.Write([]byte("\r\nError: Username and password cannot be empty.\r\n"))
		return
	}

	// Check duplicate in DB
	var exists int
	err = db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", username).Scan(&exists)
	if err != nil {
		t.Write([]byte(fmt.Sprintf("\r\nDatabase error: %v\r\n", err)))
		return
	}

	if exists > 0 {
		t.Write([]byte("\r\nRejected: Username already taken.\r\n"))
		return
	}

	// Hash password
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		t.Write([]byte(fmt.Sprintf("\r\nBcrypt error: %v\r\n", err)))
		return
	}

	// Insert
	_, err = db.Exec("INSERT INTO users (username, password_hash) VALUES (?, ?)", username, string(hash))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			t.Write([]byte("\r\nRejected: Username already taken.\r\n"))
			return
		}
		t.Write([]byte(fmt.Sprintf("\r\nDatabase error: %v\r\n", err)))
		return
	}

	t.Write([]byte("\r\nSuccess: Enrollment complete!\r\n"))
}
