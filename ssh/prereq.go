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
	slog.Info("Starting prerequisite checks...", "module", "prereq")

	cfg, err := ensureConfig(serverPath)
	if err != nil {
		return nil, nil, err
	}

	if err := overwriteProperties(serverPath); err != nil {
		return nil, nil, err
	}

	if err := checkJava(cfg); err != nil {
		return nil, nil, err
	}

	if err := verifySSHKeys(cfg, serverPath); err != nil {
		return nil, nil, err
	}

	db, err := initDatabase(serverPath)
	if err != nil {
		return nil, nil, err
	}

	slog.Info("All prerequisites met successfully", "module", "prereq")
	return cfg, db, nil
}

func ensureConfig(serverPath string) (*Config, error) {
	logger := slog.With("module", "prereq")
	propsPath := filepath.Join(serverPath, "percycraft.toml")
	logger.Info("Loading configuration", "path", propsPath)
	cfg, err := LoadConfig(propsPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load configuration: %w", err)
	}
	logger.Info("Configuration successfully loaded and validated")

	mcJarPath := filepath.Join(serverPath, "minecraft.jar")
	logger.Info("Checking for minecraft.jar", "path", mcJarPath)
	if _, err := os.Stat(mcJarPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("minecraft.jar not found in server directory: %s", mcJarPath)
	}
	logger.Info("minecraft.jar confirmed")

	return cfg, nil
}

func overwriteProperties(serverPath string) error {
	logger := slog.With("module", "prereq")
	spPath := filepath.Join(serverPath, "server.properties")
	logger.Info("Loading/Creating server.properties", "path", spPath)

	if _, err := os.Stat(spPath); os.IsNotExist(err) {
		if err := os.WriteFile(spPath, []byte(""), 0644); err != nil {
			return fmt.Errorf("failed to create server.properties: %w", err)
		}
	}

	p, err := properties.LoadFile(spPath, properties.UTF8)
	if err != nil {
		return fmt.Errorf("failed to load server.properties: %w", err)
	}

	p.Set("server-port", strconv.Itoa(MINECRAFT_PORT))
	p.Set("rcon.port", strconv.Itoa(RCON_PORT))
	p.Set("rcon.password", RCON_PASSWORD)
	p.Set("enable-rcon", "true")
	p.Set("online-mode", "false")

	p.Delete("rcon-port")
	p.Delete("rcon-password")
	p.Delete("rcon-enable")

	f, err := os.Create(spPath)
	if err != nil {
		return fmt.Errorf("failed to open server.properties for writing: %w", err)
	}
	defer f.Close()

	if _, err := p.Write(f, properties.UTF8); err != nil {
		return fmt.Errorf("failed to write server.properties: %w", err)
	}
	logger.Info("server.properties configured successfully")
	return nil
}

func checkJava(cfg *Config) error {
	logger := slog.With("module", "prereq")
	javaPath := cfg.JavaPath
	if javaPath == "" {
		logger.Info("'java-path' not set in config, searching PATH environment variable...")
		var err error
		javaPath, err = exec.LookPath("java")
		if err != nil {
			return fmt.Errorf("java not found in PATH: %w", err)
		}
	} else {
		logger.Info("Using configured java-path", "path", javaPath)
	}

	cmd := exec.Command(javaPath, "-version")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to execute Java: %w (output: %s)", err, string(output))
	}

	versionStr := strings.TrimSpace(string(output))
	if idx := strings.Index(versionStr, "\n"); idx != -1 {
		versionStr = versionStr[:idx]
	}
	logger.Info("Java version/path confirmed", "path", javaPath, "version", versionStr)
	return nil
}

func verifySSHKeys(cfg *Config, serverPath string) error {
	logger := slog.With("module", "prereq")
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
		return fmt.Errorf("failed to read private key file: %w", err)
	}
	if _, err := ssh.ParsePrivateKey(privBytes); err != nil {
		return fmt.Errorf("invalid private key format: %w", err)
	}

	logger.Info("Verifying SSH host public key", "path", pubKeyPath)
	pubBytes, err := os.ReadFile(pubKeyPath)
	if err != nil {
		return fmt.Errorf("failed to read public key file: %w", err)
	}
	if _, _, _, _, err := ssh.ParseAuthorizedKey(pubBytes); err != nil {
		return fmt.Errorf("invalid public key format: %w", err)
	}
	logger.Info("SSH host keys are valid")
	return nil
}

func initDatabase(serverPath string) (*sql.DB, error) {
	logger := slog.With("module", "prereq")
	dbPath := filepath.Join(serverPath, "percycraft-portal-users.db")
	logger.Info("Ensuring database is initialized", "path", dbPath)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT UNIQUE,
		password_hash TEXT
	)`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to initialize users table: %w", err)
	}

	// Safely add new columns if they don't exist
	db.Exec(`ALTER TABLE users ADD COLUMN enrollment_ip TEXT`)
	db.Exec(`ALTER TABLE users ADD COLUMN ssh_key TEXT`)

	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS banned_ips (
		ip TEXT PRIMARY KEY,
		username TEXT
	)`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to initialize banned_ips table: %w", err)
	}

	// Safely add username to banned_ips if it doesn't exist
	db.Exec(`ALTER TABLE banned_ips ADD COLUMN username TEXT`)

	logger.Info("Database is ready")
	return db, nil
}
