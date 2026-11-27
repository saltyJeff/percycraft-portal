// runner checks the bundled mc-server-runner wire contract in the disposable fixture.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const endpoint = "ws://127.0.0.1:8081/console"
const origin = "http://127.0.0.1:8081"

func dial(ctx context.Context, password, requestOrigin string) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		Subprotocols: []string{"mc-server-runner-ws-v1", password},
		HTTPHeader:   http.Header{"Origin": {requestOrigin}},
	})
}

func probe() error {
	password, err := os.ReadFile("/run/phase0/runner-password")
	if err != nil {
		return err
	}
	secret := strings.TrimSpace(string(password))
	if secret == "" {
		return errors.New("empty fixture password")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, neg := range []struct {
		password, origin string
		status           int
	}{
		{secret + "-wrong", origin, http.StatusUnauthorized},
		{secret, "http://other.invalid", http.StatusForbidden},
	} {
		conn, resp, err := dial(ctx, neg.password, neg.origin)
		if conn != nil {
			_ = conn.CloseNow()
		}
		if err == nil || resp == nil || resp.StatusCode != neg.status {
			return fmt.Errorf("expected HTTP %d rejection", neg.status)
		}
	}
	conn, _, err := dial(ctx, secret, origin)
	if err != nil {
		return errors.New("authenticated upgrade failed")
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	type message struct {
		Type  string            `json:"type"`
		Data  string            `json:"data,omitempty"`
		Lines []json.RawMessage `json:"lines,omitempty"`
	}
	var msg message
	if err := wsjson.Read(ctx, conn, &msg); err != nil || msg.Type != "logHistory" || len(msg.Lines) == 0 {
		return errors.New("expected populated initial logHistory")
	}
	fmt.Printf("Initial history: %d lines; negotiated subprotocol: %q\n", len(msg.Lines), conn.Subprotocol())
	marker := fmt.Sprintf("percycraft_phase0_%d", time.Now().UnixNano())
	// No newline: the runner is responsible for terminating the console command.
	if err := wsjson.Write(ctx, conn, message{Type: "stdin", Data: "say " + marker}); err != nil {
		return errors.New("stdin write failed")
	}
	for {
		msg = message{}
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			return errors.New("command output not observed")
		}
		if msg.Type == "stdout" && strings.Contains(msg.Data, marker) {
			return nil
		}
	}
}

func main() {
	if err := probe(); err != nil {
		log.Fatal(err)
	}
	fmt.Println("PASS: runner credential, origin, history, command termination and asynchronous stdout")
}
