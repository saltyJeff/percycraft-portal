package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

var bcryptHash = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./a-zA-Z0-9]{53}$`)

type externalConfig struct {
	listen, backend, keyPath, playerHash, adminHash string
}

func externalAddress(name, value string) error {
	host, port, err := net.SplitHostPort(value)
	if err != nil || host == "" || strings.ContainsAny(host, " /\t\r\n") {
		return fmt.Errorf("%s must be a host:port address", name)
	}
	if port == "" || strings.IndexFunc(port, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return fmt.Errorf("%s must contain a numeric port", name)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%s port must be between 1 and 65535", name)
	}
	return nil
}

func externalPassword(name string) (string, error) {
	value, file := os.Getenv(name), os.Getenv(name+"_FILE")
	if file != "" {
		if value != "" {
			return "", fmt.Errorf("set only one of %s and %s_FILE", name, name)
		}
		f, err := os.Open(file)
		if err != nil {
			return "", fmt.Errorf("could not open %s_FILE: %w", name, err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s_FILE must be a regular file", name)
		}
		data, err := io.ReadAll(io.LimitReader(f, 256))
		if err != nil || len(data) == 256 {
			return "", fmt.Errorf("could not read a bounded hash from %s_FILE", name)
		}
		value = strings.TrimSpace(string(data))
	}
	if cost, err := bcrypt.Cost([]byte(value)); err != nil || cost > 14 || !bcryptHash.MatchString(value) {
		return "", fmt.Errorf("%s or %s_FILE must contain a valid bcrypt hash with cost 4–14", name, name)
	}
	return value, nil
}

func loadExternalConfig() (externalConfig, error) {
	setting := func(name, fallback string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return fallback
	}
	c := externalConfig{
		listen: setting("LISTEN_ADDRESS", "0.0.0.0:25565"), backend: setting("MC_ADDRESS", "127.0.0.1:25566"),
		keyPath: setting("SSH_HOST_KEY_PATH", "/data/ssh_host_key"),
	}
	if err := externalAddress("LISTEN_ADDRESS", c.listen); err != nil {
		return c, err
	}
	if err := externalAddress("MC_ADDRESS", c.backend); err != nil {
		return c, err
	}
	if c.listen == c.backend {
		return c, errors.New("LISTEN_ADDRESS and MC_ADDRESS must be different")
	}
	var err error
	if c.playerHash, err = externalPassword("PLAYER_PASSWORD_HASH"); err != nil {
		return c, err
	}
	if c.adminHash, err = externalPassword("ADMIN_PASSWORD_HASH"); err != nil {
		return c, err
	}
	if c.playerHash == c.adminHash {
		return c, errors.New("player and administrator hashes must be different")
	}
	return c, nil
}

func ensureExternalHostKey(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 32<<10 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return errors.New("SSH_HOST_KEY_PATH must be a small regular file with no group or other permissions")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(private, "Percycraft")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ssh-host-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := pem.Encode(f, block); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Publish the complete key without replacing another instance's identity.
	if err := os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return ensureExternalHostKey(path)
}

func runExternalBackend() error {
	c, err := loadExternalConfig()
	if err != nil {
		return err
	}
	if err := ensureExternalHostKey(c.keyPath); err != nil {
		return fmt.Errorf("initialize SSH_HOST_KEY_PATH: %w", err)
	}
	runner, err := loadRunnerConsole()
	if err != nil {
		return err
	}
	if runner != nil {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go runner.run(ctx)
	}
	motd := os.Getenv("MOTD")
	if motd == "" {
		motd = "A Minecraft Server"
	}
	if len(motd) > 4096 {
		return errors.New("MOTD exceeds 4096 bytes")
	}
	status := &externalStatus{backend: c.backend, motd: motd}
	switch os.Getenv("ADMIN_DASHBOARD") {
	case "", "false":
	case "true":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		status.dashboard = newDashboard(ctx, status)
	default:
		return errors.New("ADMIN_DASHBOARD must be true or false")
	}
	period, err := authPeriod(os.Getenv("AUTH_REFRESH_PERIOD"))
	if err != nil {
		return err
	}
	authPath := filepath.Join(filepath.Dir(c.keyPath), "authorization.db")
	_, authStat := os.Lstat(authPath)
	if period != 0 || !errors.Is(authStat, os.ErrNotExist) {
		status.remembered, err = openRemembered(authPath, []byte(c.playerHash), period)
		if err != nil {
			return fmt.Errorf("open remembered authorization: %w", err)
		}
		defer status.remembered.db.Close()
	}
	if err := configureNative(status, []byte(c.playerHash)); err != nil {
		return err
	}
	lifecycle, err := loadLifecycleClient()
	if err != nil {
		return err
	}
	return serveSSH(c.listen, c.backend, c.keyPath, c.playerHash, c.adminHash, runner, status, lifecycle)
}

func handleExternalSession(ch ssh.Channel, requests <-chan *ssh.Request, backend string, role Role, runner *runnerConsole, lifecycle *lifecycleClient, remembered *rememberedAuth, dashboardLogin *dashboardSession) {
	defer ch.Close()
	for req := range requests {
		switch req.Type {
		case "pty-req", "window-change":
			_ = req.Reply(true, nil)
		case "shell":
			_ = req.Reply(true, nil)
			go ssh.DiscardRequests(requests)
			t := term.NewTerminal(ch, "percycraft> ")
			var watch chan string
			var watchDone chan struct{}
			defer func() {
				if watch != nil {
					runner.unsubscribe(watch)
				}
			}()
			fmt.Fprintln(t, "Percycraft external Paper deployment. Type 'help' for commands.")
			for {
				line, err := t.ReadLine()
				if err != nil {
					return
				}
				verb, arg, _ := strings.Cut(strings.TrimSpace(line), " ")
				privileged := role == RoleAdmin && runner != nil
				switch strings.ToLower(verb) {
				case "exit", "quit":
					_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
					return
				case "status":
					conn, err := net.DialTimeout("tcp", backend, 2*time.Second)
					if err != nil {
						fmt.Fprintln(t, "Paper TCP endpoint unavailable.")
					} else {
						_ = conn.Close()
						fmt.Fprintln(t, "Paper TCP endpoint reachable.")
					}
					if role == RoleAdmin && lifecycle != nil {
						state, err := lifecycle.request("status")
						if err != nil {
							fmt.Fprintln(t, err)
						} else {
							fmt.Fprintf(t, "Lifecycle: %s (ready: %t)\n", state.State, state.Ready)
						}
					}
					if privileged {
						_, online := runner.history(0)
						fmt.Fprintf(t, "Runner connected: %t\n", online)
					}
				case "help":
					fmt.Fprintln(t, "Commands: status, help, exit.")
					if privileged {
						fmt.Fprintln(t, "Admin: logs, watch, unwatch, console <command>.")
					}
					if role == RoleAdmin && lifecycle != nil {
						fmt.Fprintln(t, "Lifecycle: start, stop, restart.")
					}
					if role == RoleAdmin && remembered != nil {
						fmt.Fprintln(t, "Remembered login: auth-list [after-id], auth-revoke <id>, auth-revoke-all confirm.")
					}
					if dashboardLogin != nil {
						fmt.Fprintln(t, "Dashboard: dashboard (issue a one-time token).")
					}
				case "dashboard":
					if dashboardLogin == nil {
						fmt.Fprintln(t, "Unknown command. Type 'help'.")
						continue
					}
					fmt.Fprintf(t, "Open http://%s/ through this SSH connection. Token (2 minutes): %s\n", dashboardHost, dashboardLogin.issue())
				case "auth-list", "auth-revoke", "auth-revoke-all":
					if role != RoleAdmin || remembered == nil {
						fmt.Fprintln(t, "Unknown command. Type 'help'.")
						continue
					}
					runRememberedCommand(t, remembered, strings.ToLower(verb), strings.TrimSpace(arg))
				case "start", "stop", "restart":
					if role != RoleAdmin || lifecycle == nil {
						fmt.Fprintln(t, "Unknown command. Type 'help'.")
						continue
					}
					if arg != "" {
						fmt.Fprintln(t, "Lifecycle commands take no arguments.")
						continue
					}
					state, err := lifecycle.request(strings.ToLower(verb))
					if err != nil {
						fmt.Fprintln(t, err)
					} else {
						fmt.Fprintf(t, "Lifecycle: %s (ready: %t)\n", state.State, state.Ready)
					}
				case "watch", "unwatch":
					if !privileged {
						fmt.Fprintln(t, "Unknown command. Type 'help'.")
						continue
					}
					if strings.EqualFold(verb, "unwatch") {
						if watch != nil {
							runner.unsubscribe(watch)
							watch = nil
						}
						continue
					}
					if watchDone != nil {
						select {
						case <-watchDone:
						default:
							fmt.Fprintln(t, "A console watch is already active or closing.")
							continue
						}
					}
					sub, ok := runner.subscribe()
					if !ok {
						fmt.Fprintln(t, "Console watch limit reached.")
						continue
					}
					watch, watchDone = sub, make(chan struct{})
					fmt.Fprintln(t, "Watching live console output. Type unwatch to stop.")
					go func(done chan struct{}) {
						defer close(done)
						defer runner.unsubscribe(sub)
						for text := range sub {
							if _, err := fmt.Fprintln(t, text); err != nil {
								return
							}
						}
						fmt.Fprintln(t, "Console watch ended; use logs for recent history.")
					}(watchDone)
				case "logs", "console":
					if !privileged {
						fmt.Fprintln(t, "Unknown command. Type 'help'.")
						continue
					}
					if strings.EqualFold(verb, "logs") {
						lines, online := runner.history(20)
						fmt.Fprintf(t, "Recent console output (up to 20 entries; runner connected: %t):\n", online)
						for _, text := range lines {
							fmt.Fprintln(t, text)
						}
					} else if err := runner.send(arg); err != nil {
						fmt.Fprintln(t, err)
					} else {
						fmt.Fprintln(t, "Sent to runner; execution not confirmed. Use logs to check output.")
					}
				default:
					fmt.Fprintln(t, "Unknown command. Type 'help'.")
				}
			}
		default:
			_ = req.Reply(false, nil)
		}
	}
}
