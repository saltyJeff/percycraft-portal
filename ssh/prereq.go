package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// CheckPrerequisites performs all necessary checks before starting the SSH server.
func CheckPrerequisites(serverPath string) (*Config, *sql.DB, error) {
	logger := slog.With("module", "prereq")
	logger.Info("Starting prerequisite checks...")

	// 1. Check configuration (rename properties.go to config.go) using existing code.
	propsPath := filepath.Join(serverPath, "percycraft.toml")
	logger.Info("Loading configuration", "path", propsPath)
	cfg, err := LoadConfig(propsPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load configuration: %w", err)
	}
	logger.Info("Configuration successfully loaded and validated")

	// 2. Check for Java accessible through java-path or PATH env var.
	javaPath := cfg.JavaPath
	if javaPath == "" {
		logger.Info("'java-path' not set in config, searching PATH environment variable...")
		var err error
		javaPath, err = exec.LookPath("java")
		if err != nil {
			return nil, nil, fmt.Errorf("java not found in PATH: %w", err)
		}
	} else {
		logger.Info("Using configured java-path", "path", javaPath)
	}

	cmd := exec.Command(javaPath, "-version")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to execute Java: %w (output: %s)", err, string(output))
	}

	versionStr := strings.TrimSpace(string(output))
	if idx := strings.Index(versionStr, "\n"); idx != -1 {
		versionStr = versionStr[:idx]
	}
	logger.Info("Java version/path confirmed", "path", javaPath, "version", versionStr)

	// 3. Check inside config that the SSH ID files exist and are valid.
	privKeyPath := cfg.SSHHostPrivateKeyPath
	if !filepath.IsAbs(privKeyPath) {
		privKeyPath = filepath.Join(serverPath, privKeyPath)
	}
	pubKeyPath := cfg.SSHHostPublicKeyPath
	if !filepath.IsAbs(pubKeyPath) {
		pubKeyPath = filepath.Join(serverPath, pubKeyPath)
	}

	// Ensure keys exist first
	if err := ensureKeys(privKeyPath, pubKeyPath); err != nil {
		return nil, nil, fmt.Errorf("failed to ensure keys: %w", err)
	}

	logger.Info("Verifying SSH host private key", "path", privKeyPath)
	privBytes, err := os.ReadFile(privKeyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read private key file: %w", err)
	}
	if _, err := ssh.ParsePrivateKey(privBytes); err != nil {
		return nil, nil, fmt.Errorf("invalid private key format: %w", err)
	}

	logger.Info("Verifying SSH host public key", "path", pubKeyPath)
	pubBytes, err := os.ReadFile(pubKeyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read public key file: %w", err)
	}
	if _, _, _, _, err := ssh.ParseAuthorizedKey(pubBytes); err != nil {
		return nil, nil, fmt.Errorf("invalid public key format: %w", err)
	}
	logger.Info("SSH host keys are valid")

	// 4. Make sure database created.
	dbPath := filepath.Join(serverPath, "percycraft-portal-users.db")
	logger.Info("Ensuring database is initialized", "path", dbPath)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open database: %w", err)
	}

	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT UNIQUE,
		password_hash TEXT
	)`)
	if err != nil {
		db.Close()
		return nil, nil, fmt.Errorf("failed to initialize users table: %w", err)
	}
	logger.Info("Database is ready")

	logger.Info("All prerequisites met successfully")
	return cfg, db, nil
}

func ensureKeys(privPath, pubPath string) error {
	if _, err := os.Stat(privPath); err == nil {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(privPath), 0755); err != nil {
		return err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}

	privBytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}

	privPem := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: privBytes,
	})

	if err := os.WriteFile(privPath, privPem, 0600); err != nil {
		return err
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return err
	}

	pubBytes := ssh.MarshalAuthorizedKey(sshPub)
	if err := os.WriteFile(pubPath, pubBytes, 0644); err != nil {
		return err
	}

	return nil
}
