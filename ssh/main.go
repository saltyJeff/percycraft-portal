package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"database/sql"
	"os/signal"
	"syscall"

	_ "modernc.org/sqlite"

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

	cfg, db, err := CheckPrerequisites(serverPath)
	if err != nil {
		slog.Error("Prerequisite checks failed. Exiting.", "error", err)
		os.Exit(1)
	}
	defer db.Close()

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

	StartHTTPServer(serverPath)

	logger := slog.With("module", "server")

	port := cfg.Port
	adminUser := cfg.AdminUser
	adminPasswordHash := cfg.AdminPassword
	enrollmentPasswordHash := cfg.EnrollmentPassword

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
			user := c.User()
			if user == adminUser {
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
			} else if user == "enroll" {
				if enrollmentPasswordHash == "" {
					return nil, fmt.Errorf("enrollment password not configured")
				}
				err := bcrypt.CompareHashAndPassword([]byte(enrollmentPasswordHash), pass)
				if err == nil {
					return &ssh.Permissions{
						Extensions: map[string]string{
							"role": "enroll",
						},
					}, nil
				}
			}

			// Check database for users
			var passHash string
			err := db.QueryRow("SELECT password_hash FROM users WHERE username = ?", user).Scan(&passHash)
			if err == nil {
				err = bcrypt.CompareHashAndPassword([]byte(passHash), pass)
				if err == nil {
					logger.Info("user authenticated successfully from database", "username", user)
					return &ssh.Permissions{
						Extensions: map[string]string{
							"role": "user",
						},
					}, nil
				} else {
					logger.Error("bcrypt comparison failed for database user", "username", user, "error", err)
				}
			} else if err == sql.ErrNoRows {
				logger.Warn("user not found in database", "username", user)
			} else {
				logger.Error("database query failed in password callback", "error", err)
			}

			return nil, fmt.Errorf("invalid credentials")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, pubKey ssh.PublicKey) (*ssh.Permissions, error) {
			user := c.User()
			var sshKeyStr sql.NullString
			err := db.QueryRow("SELECT ssh_key FROM users WHERE username = ?", user).Scan(&sshKeyStr)
			if err == nil && sshKeyStr.Valid && sshKeyStr.String != "" {
				allowedKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(sshKeyStr.String))
				if err == nil && bytes.Equal(allowedKey.Marshal(), pubKey.Marshal()) {
					logger.Info("user authenticated successfully with public key", "username", user)
					return &ssh.Permissions{
						Extensions: map[string]string{
							"role": "user",
						},
					}, nil
				}
			}
			return nil, fmt.Errorf("invalid public key")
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

		go handleConnection(nConn, config, db, cfg.BcryptCost, adminUser)
	}
}

func handleConnection(nConn net.Conn, config *ssh.ServerConfig, db *sql.DB, bcryptCost int, adminUser string) {
	sshConn, chans, reqs, err := ssh.NewServerConn(nConn, config)
	if err != nil {
		nConn.Close()
		return
	}
	defer sshConn.Close()

	tracker.RegisterConnection(sshConn.User(), sshConn)
	defer tracker.UnregisterConnection(sshConn.User(), sshConn)

	go ssh.DiscardRequests(reqs)

	role := sshConn.Permissions.Extensions["role"]

	for newChannel := range chans {
		if newChannel.ChannelType() == "direct-tcpip" {
			if role == "admin" || role == "user" {
				var payload struct {
					DestAddr   string
					DestPort   uint32
					OriginAddr string
					OriginPort uint32
				}
				if err := ssh.Unmarshal(newChannel.ExtraData(), &payload); err != nil {
					newChannel.Reject(ssh.ConnectionFailed, "bad payload")
					continue
				}

				if payload.DestPort == MINECRAFT_PORT || (role == "admin" && payload.DestPort == HTTP_PORT) {
					go handleForward(sshConn.User(), newChannel, payload.DestAddr, payload.DestPort)
				} else {
					newChannel.Reject(ssh.Prohibited, fmt.Sprintf("forwarding to port %d is prohibited", payload.DestPort))
				}
			} else {
				newChannel.Reject(ssh.Prohibited, "port forwarding not allowed")
			}
		} else if newChannel.ChannelType() == "session" {
			ch, reqs, err := newChannel.Accept()
			if err != nil {
				continue
			}
			go handleSession(ch, reqs, role, db, bcryptCost, sshConn.RemoteAddr(), sshConn.User(), adminUser)
		} else {
			newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
		}
	}
}

func handleForward(username string, newChan ssh.NewChannel, destAddr string, destPort uint32) {
	target := net.JoinHostPort(destAddr, strconv.Itoa(int(destPort)))
	conn, err := net.Dial("tcp", target)
	if err != nil {
		newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer conn.Close()

	ch, reqs, err := newChan.Accept()
	if err != nil {
		return
	}
	defer ch.Close()

	go ssh.DiscardRequests(reqs)

	localPort := 0
	if tcpAddr, ok := conn.LocalAddr().(*net.TCPAddr); ok {
		localPort = tcpAddr.Port
	}

	if localPort != 0 && destPort == MINECRAFT_PORT {
		tracker.AddForwardingPort(username, localPort)
		defer tracker.RemoveForwardingPort(username, localPort)
	}

	errCh := make(chan error, 2)
	go func() {
		_, err := io.Copy(ch, conn)
		errCh <- err
	}()
	go func() {
		_, err := io.Copy(conn, ch)
		errCh <- err
	}()

	<-errCh
}

func handleSession(ch ssh.Channel, reqs <-chan *ssh.Request, role string, db *sql.DB, bcryptCost int, remoteAddr net.Addr, username string, adminUser string) {
	defer ch.Close()

	for req := range reqs {
		switch req.Type {
		case "pty-req", "env":
			req.Reply(true, nil)
		case "shell", "exec":
			req.Reply(true, nil)
			if role == "enroll" {
				runEnrollFlow(ch, db, bcryptCost, remoteAddr, adminUser)
				return
			} else if role == "admin" {
				runAdminTUI(ch, db)
				return
			} else {
				ch.Write([]byte("Welcome to Percycraft SSH Portal\n"))

				tracker.RegisterSession(ch)
				defer tracker.UnregisterSession(ch)

				if MCManager.IsRunning() {
					ch.Write([]byte(fmt.Sprintf("Minecraft server is UP (Uptime: %s)\n", MCManager.GetUptime())))
				} else {
					ch.Write([]byte("Minecraft server is CLOSED\n"))
				}

				runUserTUI(ch, db, username)
				return
			}
		default:
			req.Reply(false, nil)
		}
	}
}
