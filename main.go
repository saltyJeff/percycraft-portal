package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"os/signal"
	"syscall"

	"encoding/binary"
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
			user := c.User()
			if user == "admin" {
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
			} else if user == "player" {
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

		go handleConnection(nConn, config, cfg.BcryptCost, port)
	}
}

func handleConnection(nConn net.Conn, config *ssh.ServerConfig, bcryptCost int, sshPort string) {
	sshConn, chans, reqs, err := ssh.NewServerConn(nConn, config)
	if err != nil {
		nConn.Close()
		return
	}
	defer sshConn.Close()

	go func() {
		for req := range reqs {
			switch req.Type {
			case "keepalive@openssh.com":
				req.Reply(true, nil)
			default:
				req.Reply(false, nil)
			}
		}
	}()

	role := sshConn.Permissions.Extensions["role"]
	notifier := make(chan string, 10)

	for newChannel := range chans {
		if newChannel.ChannelType() == "direct-tcpip" {
			if role == "admin" || role == "player" {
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
					go handleForward(sshConn.User(), newChannel, payload.DestAddr, payload.DestPort, notifier)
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
			go handleSession(ch, reqs, role, bcryptCost, sshConn.RemoteAddr(), sshConn.User(), notifier, sshPort)
		} else {
			newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
		}
	}
}

func handleForward(username string, newChan ssh.NewChannel, destAddr string, destPort uint32, notifier chan<- string) {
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

	select {
	case notifier <- fmt.Sprintf("Port forward to %d established", destPort):
	default:
	}

	go ssh.DiscardRequests(reqs)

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

	select {
	case notifier <- fmt.Sprintf("Port forward to %d closed", destPort):
	default:
	}
}

func handleSession(ch ssh.Channel, reqs <-chan *ssh.Request, role string, bcryptCost int, remoteAddr net.Addr, username string, notifier <-chan string, sshPort string) {
	defer ch.Close()

	for req := range reqs {
		switch req.Type {
		case "pty-req":
			if len(req.Payload) >= 8 {
				w := binary.BigEndian.Uint32(req.Payload[0:4])
				h := binary.BigEndian.Uint32(req.Payload[4:8])
				// We don't have the terminal object yet, but we can store this if needed.
				// However, for most cases, the terminal is created *after* shell/exec.
				_ = w
				_ = h
			}
			req.Reply(true, nil)
		case "window-change":
			if len(req.Payload) >= 8 {
				w := binary.BigEndian.Uint32(req.Payload[0:4])
				h := binary.BigEndian.Uint32(req.Payload[4:8])
				// This will be handled if we have a way to pass it to the TUI.
				_ = w
				_ = h
			}
			req.Reply(true, nil)
		case "env":
			req.Reply(true, nil)
		case "shell", "exec":
			req.Reply(true, nil)
			if role == "admin" {
				runAdminTUI(ch, reqs)
				return
			} else {
				ch.Write([]byte("Welcome to Percycraft SSH Portal\r\n"))

				if MCManager.IsRunning() {
					ch.Write([]byte(fmt.Sprintf("Minecraft server is UP (Uptime: %s)\r\n", MCManager.GetUptime())))
				} else {
					ch.Write([]byte("Minecraft server is CLOSED\r\n"))
				}

				ch.Write([]byte("Session active for port forwarding.\r\n"))
				ch.Write([]byte("-----------------------------------------------------------------\r\n"))
				ch.Write([]byte("Waiting for you to open a port forward...\r\n"))
				ch.Write([]byte("If you didn't run this session with -L, make sure to exit and do so.\r\n"))
				ch.Write([]byte(fmt.Sprintf("Command: ssh -L %d:localhost:%d %s@<this-ip> -p %s\r\n", MINECRAFT_PORT, MINECRAFT_PORT, username, sshPort)))
				ch.Write([]byte("Then point your Minecraft client to 'localhost'.\r\n"))
				ch.Write([]byte("Press CTRL+C to close.\r\n"))
				ch.Write([]byte("-----------------------------------------------------------------\r\n"))

				go func() {
					for msg := range notifier {
						ch.Write([]byte(fmt.Sprintf("\r\n[Portal] %s\r\n", msg)))
					}
				}()

				// Keep session open until client disconnects
				io.Copy(io.Discard, ch)
				return
			}
		default:
			req.Reply(false, nil)
		}
	}
}
