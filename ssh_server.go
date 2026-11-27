package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func handleConnection(nConn net.Conn, config *ssh.ServerConfig, sshPort string) {
	handleSSHConnection(nConn, config, sshPort, "", nil, nil, nil, nil)
}

func handleSSHConnection(nConn net.Conn, config *ssh.ServerConfig, sshPort, backend string, runner *runnerConsole, lifecycle *lifecycleClient, remembered *rememberedAuth, dash *dashboard) {
	defer nConn.Close()
	id := nConn.RemoteAddr().String()
	RegisterConnection(id)
	defer UnregisterConnection(id)

	if backend != "" {
		_ = nConn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	sshConn, chans, reqs, err := ssh.NewServerConn(nConn, config)
	if err != nil {
		return
	}
	defer sshConn.Close()
	if backend != "" {
		_ = nConn.SetDeadline(time.Time{})
	}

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

	role := Role(sshConn.User())
	var dashboardOwner context.Context
	if role == RoleAdmin && dash != nil {
		var cancel context.CancelFunc
		dashboardOwner, cancel = context.WithCancel(context.Background())
		defer cancel()
	}

	activeChannels := make(chan struct{}, 8)
	for newChannel := range chans {
		launch := func(work func()) {
			if backend == "" {
				go work()
				return
			}
			select {
			case activeChannels <- struct{}{}:
				go func() {
					defer func() { <-activeChannels }()
					work()
				}()
			default:
				_ = newChannel.Reject(ssh.ResourceShortage, "too many channels")
			}
		}
		if newChannel.ChannelType() == "direct-tcpip" {
			if role == RoleAdmin || role == RolePlayer {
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

				if dashboardOwner != nil && payload.DestPort == 8080 && (payload.DestAddr == "localhost" || payload.DestAddr == "127.0.0.1") {
					launch(func() { dash.forward(newChannel, dashboardOwner, func() { _ = nConn.Close() }) })
					continue
				}
				if backend != "" && payload.DestPort != MINECRAFT_PORT {
					newChannel.Reject(ssh.Prohibited, "only gameplay forwarding is available")
					continue
				}
				if validateForwardConnection(role, payload.DestAddr, payload.DestPort) {
					target := backend
					if target == "" {
						target = net.JoinHostPort(payload.DestAddr, strconv.Itoa(int(payload.DestPort)))
					}
					launch(func() { handleForward(id, newChannel, target, payload.DestPort) })
				} else {
					newChannel.Reject(ssh.Prohibited, fmt.Sprintf("forwarding to %s:%d is prohibited", payload.DestAddr, payload.DestPort))
				}
			} else {
				newChannel.Reject(ssh.Prohibited, "port forwarding not allowed")
			}
		} else if newChannel.ChannelType() == "session" {
			launch(func() {
				ch, reqs, err := newChannel.Accept()
				if err != nil {
					return
				}
				if backend != "" {
					handleExternalSession(ch, reqs, backend, role, runner, lifecycle, remembered)
				} else {
					handleSession(id, sshConn, ch, reqs, role, sshPort)
				}
			})
		} else {
			newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
		}
	}
}

func handleForward(connID string, newChan ssh.NewChannel, target string, destPort uint32) {
	conn, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil {
		newChan.Reject(ssh.ConnectionFailed, "backend unavailable")
		return
	}
	defer conn.Close()

	ch, reqs, err := newChan.Accept()
	if err != nil {
		return
	}
	defer ch.Close()

	SendMsg(connID, fmt.Sprintf("[Portal] Port forward to %d established", destPort))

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

	SendMsg(connID, fmt.Sprintf("[Portal] Port forward to %d closed", destPort))
}

func handleSession(connID string, sshConn *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request, role Role, sshPort string) {
	defer sshConn.Close()
	defer ch.Close()

	for req := range reqs {
		switch req.Type {
		case "pty-req":
			req.Reply(true, nil)
		case "window-change":
			req.Reply(true, nil)
		case "env":
			req.Reply(true, nil)
		case "shell", "exec":
			req.Reply(true, nil)
			switch role {
			case RoleAdmin:
				runAdminTUI(connID, ch)
			case RolePlayer:
				runPlayerTUI(connID, ch, sshPort)
			}
			status := struct{ Status uint32 }{0}
			ch.SendRequest("exit-status", false, ssh.Marshal(&status))
			return
		default:
			req.Reply(false, nil)
		}
	}
}

func validateForwardConnection(role Role, destAddr string, destPort uint32) bool {
	if destAddr != "localhost" && destAddr != "127.0.0.1" {
		slog.Warn("Rejected port forward: non-localhost destination", "destAddr", destAddr)
		return false
	}

	switch role {
	case RolePlayer:
		if destPort == MINECRAFT_PORT {
			return true
		}
	case RoleAdmin:
		if destPort == MINECRAFT_PORT || destPort == HTTP_PORT {
			return true
		}
	}

	slog.Warn("Rejected port forward: prohibited port for role", "role", role, "destPort", destPort)
	return false
}

func StartSSHServer(cfg *Config, serverPath string) error {
	port := strconv.Itoa(cfg.Port)
	privKeyPath := cfg.SSHHostPrivateKeyPath
	if !filepath.IsAbs(privKeyPath) {
		privKeyPath = filepath.Join(serverPath, privKeyPath)
	}
	return serveSSH(context.Background(), ":"+port, "", privKeyPath, cfg.PlayerPassword, cfg.AdminPassword, nil, nil, nil)
}

func newSSHConfig(privKeyPath, playerPasswordHash, adminPasswordHash string) (*ssh.ServerConfig, error) {
	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			switch c.User() {
			case string(RoleAdmin):
				if adminPasswordHash == "" {
					return nil, fmt.Errorf("admin password not configured")
				}
				err := bcrypt.CompareHashAndPassword([]byte(adminPasswordHash), pass)
				if err == nil {
					return &ssh.Permissions{}, nil
				}
			case string(RolePlayer):
				if playerPasswordHash == "" {
					return nil, fmt.Errorf("player password not configured")
				}
				err := bcrypt.CompareHashAndPassword([]byte(playerPasswordHash), pass)
				if err == nil {
					return &ssh.Permissions{}, nil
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
		return nil, fmt.Errorf("failed to read private key: %w", err)
	}

	private, err := ssh.ParsePrivateKey(privateBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse private key: %w", err)
	}

	config.AddHostKey(private)
	return config, nil
}

func serveSSH(ctx context.Context, address, backend, keyPath, playerHash, adminHash string, runner *runnerConsole, status *externalStatus, lifecycle *lifecycleClient) error {
	config, err := newSSHConfig(keyPath, playerHash, adminHash)
	if err != nil {
		return err
	}
	if backend != "" {
		config.MaxAuthTries = 3
		verify := config.PasswordCallback
		workers := make(chan struct{}, 4)
		config.PasswordCallback = func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			select {
			case workers <- struct{}{}:
				defer func() { <-workers }()
				perms, err := verify(c, pass)
				if err != nil && status != nil && status.stats != nil {
					status.stats.rejectedAuths.Add(1)
				}
				return perms, err
			default:
				if status != nil && status.stats != nil {
					status.stats.rejectedAuths.Add(1)
				}
				return nil, fmt.Errorf("authentication busy")
			}
		}
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", address, err)
	}
	defer listener.Close()
	logger := slog.With("module", "ssh-server")
	logger.Info("SSH server listening", "address", address)
	return serveSSHListener(ctx, listener, config, backend, runner, status, lifecycle)
}

func serveSSHListener(ctx context.Context, listener net.Listener, config *ssh.ServerConfig, backend string, runner *runnerConsole, status *externalStatus, lifecycle *lifecycleClient) error {
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	var active sync.WaitGroup
	defer active.Wait()
	logger := slog.With("module", "ssh-server")
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	connections := make(chan struct{}, 64)
	for {
		nConn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			logger.Error("failed to accept incoming connection", "error", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}

		if backend == "" {
			go handleConnection(nConn, config, port)
			continue
		}
		select {
		case connections <- struct{}{}:
			active.Go(func() {
				defer func() { <-connections }()
				defer nConn.Close()
				stop := context.AfterFunc(ctx, func() { _ = nConn.Close() })
				defer stop()
				var conn net.Conn = nConn
				if status != nil {
					r := bufio.NewReaderSize(nConn, 512)
					if status.stats != nil {
						status.stats.pendingDetections.Add(1)
					}
					isSSH, err := detectExternal(nConn, r)
					if status.stats != nil {
						status.stats.pendingDetections.Add(-1)
					}
					if err != nil {
						return
					}
					if !isSSH {
						status.serve(nConn, r)
						return
					}
					if nConn.SetReadDeadline(time.Time{}) != nil {
						return
					}
					conn = replayConn{Conn: nConn, reader: r}
				}
				var remembered *rememberedAuth
				var dash *dashboard
				if status != nil {
					remembered, dash = status.remembered, status.dashboard
					if status.stats != nil {
						status.stats.activeSSH.Add(1)
						defer status.stats.activeSSH.Add(-1)
					}
				}
				handleSSHConnection(conn, config, port, backend, runner, lifecycle, remembered, dash)
			})
		default:
			if status != nil && status.stats != nil {
				status.stats.rejectedConnections.Add(1)
			}
			_ = nConn.Close()
		}
	}
}
