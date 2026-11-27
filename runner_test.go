package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestRunnerHistoryBudget(t *testing.T) {
	r := &runnerConsole{}
	for range 2000 {
		r.appendLocked("\x1b[2J" + strings.Repeat("x", 1024))
	}
	if r.bytes > runnerHistoryBytes || len(r.lines) > runnerHistoryLines || strings.Contains(r.lines[0], "\x1b") {
		t.Fatal("history budget or terminal sanitization failed")
	}
	if err := r.send("say hi\nstop"); err == nil {
		t.Fatal("accepted multiple commands")
	}
}

func TestRunnerWatchLimit(t *testing.T) {
	r := &runnerConsole{}
	var first chan string
	for i := range 8 {
		ch, ok := r.subscribe()
		if !ok {
			t.Fatalf("watch %d rejected below the limit", i)
		}
		if i == 0 {
			first = ch
		}
	}
	if _, ok := r.subscribe(); ok {
		t.Fatal("accepted excess watch")
	}
	r.unsubscribe(first)
	r.unsubscribe(first)
	if _, ok := r.subscribe(); !ok {
		t.Fatal("unsubscribe did not release capacity")
	}
}

func TestRunnerRequiresLoopback(t *testing.T) {
	t.Setenv("RUNNER_ADDRESS", "minecraft:8081")
	t.Setenv("RUNNER_PASSWORD_FILE", "unused")
	if _, err := loadRunnerConsole(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("expected loopback validation, got %v", err)
	}
}

func TestExternalAdminConsole(t *testing.T) {
	secret := os.Getenv("PHASE2_ADMIN_PASSWORD")
	if secret == "" {
		t.Skip("requires disposable Phase 2 deployment")
	}
	addr := os.Getenv("PHASE1_SSH_ADDRESS")
	raw, err := base64.StdEncoding.DecodeString(os.Getenv("PHASE1_SSH_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParsePublicKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"player", "admin"} {
		t.Run(user, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			dialer := &net.Dialer{}
			conn, err := dialer.DialContext(ctx, "tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			deadline, _ := ctx.Deadline()
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			password := secret
			if user == "player" {
				password = "test"
			}
			cc, ch, req, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(password)}, HostKeyCallback: ssh.FixedHostKey(key)})
			if err != nil {
				t.Fatal(err)
			}
			client := ssh.NewClient(cc, ch, req)
			defer client.Close()
			if forward, err := client.Dial("tcp", "localhost:8081"); err == nil {
				forward.Close()
				t.Fatal("runner forwarding allowed")
			}
			sess, err := client.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			in, err := sess.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			output, err := sess.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := sess.Shell(); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(output)
			read := func() string {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatalf("reading SSH shell: %v", err)
				}
				return line
			}
			until := func(marker string) {
				for {
					if strings.Contains(read(), marker) {
						return
					}
				}
			}
			send := func(line string) {
				if _, err := fmt.Fprint(in, line+"\r"); err != nil {
					t.Fatal(err)
				}
			}
			if user == "player" {
				send("logs")
				until("Unknown command")
				send("console say denied")
				until("Unknown command")
				return
			}
			for {
				send("status")
				until("Runner connected:") /* the next logs poll also tolerates delayed readiness */
				send("logs")
				for {
					line := read()
					if strings.Contains(line, "Recent console output") {
						if strings.Contains(line, "true") {
							goto ready
						}
						break
					}
				}
				time.Sleep(250 * time.Millisecond)
			}
		ready:
			marker := fmt.Sprintf("phase2_%d", time.Now().UnixNano())
			send("watch")
			until("Watching live console output")
			send("console say " + marker)
			for sent, observed := false, false; !sent || !observed; {
				line := read()
				sent = sent || strings.Contains(line, "Sent to runner")
				observed = observed || (strings.Contains(line, marker) && !strings.Contains(line, "console say"))
			}
			send("unwatch")
			until("Console watch ended")
			for {
				send("logs")
				send("help")
				found := false
				for {
					line := read()
					if strings.Contains(line, marker) {
						found = true
					}
					if strings.Contains(line, "Admin: logs") {
						break
					}
				}
				if found {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
		})
	}
}
