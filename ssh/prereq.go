package main

import (
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/magiconair/properties"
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

	// Check for minecraft.jar
	mcJarPath := filepath.Join(serverPath, "minecraft.jar")
	logger.Info("Checking for minecraft.jar", "path", mcJarPath)
	if _, err := os.Stat(mcJarPath); os.IsNotExist(err) {
		return nil, nil, fmt.Errorf("minecraft.jar not found in server directory: %s", mcJarPath)
	}
	logger.Info("minecraft.jar confirmed")

	// Override server.properties
	spPath := filepath.Join(serverPath, "server.properties")
	logger.Info("Loading/Creating server.properties", "path", spPath)

	// Create empty file if not exists
	if _, err := os.Stat(spPath); os.IsNotExist(err) {
		if err := os.WriteFile(spPath, []byte(""), 0644); err != nil {
			return nil, nil, fmt.Errorf("failed to create server.properties: %w", err)
		}
	}

	p, err := properties.LoadFile(spPath, properties.UTF8)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load server.properties: %w", err)
	}

	p.Set("server-port", strconv.Itoa(MINECRAFT_PORT))
	p.Set("rcon.port", strconv.Itoa(RCON_PORT))
	p.Set("rcon-port", strconv.Itoa(RCON_PORT))
	p.Set("rcon.password", RCON_PASSWORD)
	p.Set("rcon-password", RCON_PASSWORD)
	p.Set("enable-rcon", "true")
	p.Set("rcon-enable", "true")

	f, err := os.Create(spPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open server.properties for writing: %w", err)
	}
	defer f.Close()

	if _, err := p.Write(f, properties.UTF8); err != nil {
		return nil, nil, fmt.Errorf("failed to write server.properties: %w", err)
	}
	logger.Info("server.properties configured successfully")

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
