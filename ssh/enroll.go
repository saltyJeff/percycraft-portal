package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

var (
	enrollingUsers = make(map[string]bool)
	enrollingMutex sync.Mutex
)

func runEnrollFlow(ch ssh.Channel, db *sql.DB, bcryptCost int) {
	scanner := bufio.NewScanner(ch)

	ch.Write([]byte("--- Percycraft Portal User Enrollment ---\r\n"))

	ch.Write([]byte("Enter desired username: "))
	if !scanner.Scan() {
		return
	}
	username := strings.TrimSpace(scanner.Text())

	if username == "" {
		ch.Write([]byte("\r\nError: Username cannot be empty.\r\n"))
		return
	}

	enrollingMutex.Lock()
	if enrollingUsers[username] {
		enrollingMutex.Unlock()
		ch.Write([]byte("\r\nRejected: Username is currently being registered by another user.\r\n"))
		return
	}

	// Check duplicate in DB
	var exists int
	err := db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", username).Scan(&exists)
	if err != nil {
		enrollingMutex.Unlock()
		ch.Write([]byte(fmt.Sprintf("\r\nDatabase error: %v\r\n", err)))
		return
	}

	if exists > 0 {
		enrollingMutex.Unlock()
		ch.Write([]byte("\r\nRejected: Username already taken.\r\n"))
		return
	}

	enrollingUsers[username] = true
	enrollingMutex.Unlock()

	defer func() {
		enrollingMutex.Lock()
		delete(enrollingUsers, username)
		enrollingMutex.Unlock()
	}()

	ch.Write([]byte("Enter desired password: "))
	if !scanner.Scan() {
		return
	}
	password := strings.TrimSpace(scanner.Text())

	if password == "" {
		ch.Write([]byte("\r\nError: Password cannot be empty.\r\n"))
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
