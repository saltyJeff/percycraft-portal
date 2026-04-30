package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"os/signal"
	"syscall"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func main() {
	var serverPath string
	flag.StringVar(&serverPath, "server-path", "", "Path to server directory")
	flag.Parse()

	if serverPath == "" {
		slog.Error("--server-path is required")
		os.Exit(1)
	}

	cfg, err := CheckPrerequisites(serverPath)
	if err != nil {
		slog.Error("Prerequisite checks failed. Exiting.", "error", err)
		os.Exit(1)
	}

	if err := MCManager.Start(serverPath, cfg); err != nil {
		slog.Error("Failed to start Minecraft server", "error", err)
		os.Exit(1)
	}
	defer MCManager.Stop()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		slog.Info("Termination signal received. Shutting down Minecraft server...")
		MCManager.Stop()
		os.Exit(0)
	}()

	go func() {
		for event := range MCManager.Events {
			msg := "[Status] " + event
			ForEachConnection(func(conn *Connection) {
				select {
				case conn.WriteCh <- msg:
				default:
				}
			})
		}
	}()

	StartHTTPServer(serverPath)

	logger := slog.With("module", "server")

	port := cfg.Port

	adminPasswordHash := cfg.AdminPassword
	playerPasswordHash := cfg.PlayerPassword

	privKeyPath := cfg.SSHHostPrivateKeyPath
	if !filepath.IsAbs(privKeyPath) {
		privKeyPath = filepath.Join(serverPath, privKeyPath)
	}

	pubKeyPath := cfg.SSHHostPublicKeyPath
	if !filepath.IsAbs(pubKeyPath) {
		pubKeyPath = filepath.Join(serverPath, pubKeyPath)
	}

	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			switch c.User() {
			case "admin":
				if adminPasswordHash == "" {
					return nil, fmt.Errorf("admin password not configured")
				}
				err := bcrypt.CompareHashAndPassword([]byte(adminPasswordHash), pass)
				if err == nil {
					return &ssh.Permissions{
						Extensions: map[string]string{
							"role": "admin",
						},
					}, nil
				}
			case "player":
				if playerPasswordHash == "" {
					return nil, fmt.Errorf("player password not configured")
				}
				err := bcrypt.CompareHashAndPassword([]byte(playerPasswordHash), pass)
				if err == nil {
					return &ssh.Permissions{
						Extensions: map[string]string{
							"role": "player",
						},
					}, nil
				}
			}

			return nil, fmt.Errorf("invalid credentials")
		},
		Config: ssh.Config{
			KeyExchanges: []string{
				"curve25519-sha256@libssh.org",
				"ecdh-sha2-nistp256",
				"ecdh-sha2-nistp384",
				"ecdh-sha2-nistp521",
				"diffie-hellman-group-exchange-sha256",
				"diffie-hellman-group14-sha256",
			},
			Ciphers: []string{
				"chacha20-poly1305@openssh.com",
				"aes128-gcm@openssh.com",
				"aes256-gcm@openssh.com",
				"aes128-ctr",
				"aes192-ctr",
				"aes256-ctr",
			},
			MACs: []string{
				"hmac-sha2-256-etm@openssh.com",
				"hmac-sha2-512-etm@openssh.com",
				"hmac-sha2-256",
				"hmac-sha2-512",
			},
		},
	}

	privateBytes, err := os.ReadFile(privKeyPath)
	if err != nil {
		logger.Error("failed to read private key", "error", err)
		os.Exit(1)
	}

	private, err := ssh.ParsePrivateKey(privateBytes)
	if err != nil {
		logger.Error("failed to parse private key", "error", err)
		os.Exit(1)
	}

	config.AddHostKey(private)

	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		logger.Error("failed to listen on port", "port", port, "error", err)
		os.Exit(1)
	}
	logger.Info("SSH server listening", "port", port)

	for {
		nConn, err := listener.Accept()
		if err != nil {
			logger.Error("failed to accept incoming connection", "error", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}

		go handleConnection(nConn, config, port)
	}
}
