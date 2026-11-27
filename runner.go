package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const runnerProtocol = "mc-server-runner-ws-v1"
const runnerReadLimit = 1 << 20
const runnerHistoryBytes = 64 << 10
const runnerHistoryLines = 512

var runnerToken = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

type runnerConsole struct {
	endpoint, origin, password string
	mu                         sync.Mutex
	conn                       *websocket.Conn
	lines                      []string
	bytes                      int
	writes                     chan struct{}
	watchers                   map[chan string]struct{}
}

type runnerMessage struct {
	Type  string            `json:"type"`
	Data  string            `json:"data,omitempty"`
	Lines []json.RawMessage `json:"lines,omitempty"`
}

func loadRunnerConsole() (*runnerConsole, error) {
	addr, path := os.Getenv("RUNNER_ADDRESS"), os.Getenv("RUNNER_PASSWORD_FILE")
	if addr == "" && path == "" {
		return nil, nil
	}
	if path == "" {
		return nil, errors.New("RUNNER_PASSWORD_FILE is required with RUNNER_ADDRESS")
	}
	if err := externalAddress("RUNNER_ADDRESS", addr); err != nil {
		return nil, err
	}
	host, _, _ := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("RUNNER_ADDRESS must use a loopback IP for the unencrypted runner transport")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not open RUNNER_PASSWORD_FILE")
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("RUNNER_PASSWORD_FILE must be a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, 256))
	secret := strings.TrimSpace(string(b))
	if err != nil || len(b) == 256 || !runnerToken.MatchString(secret) {
		return nil, errors.New("RUNNER_PASSWORD_FILE must contain a 32–128 character URL-safe token")
	}
	return &runnerConsole{endpoint: (&url.URL{Scheme: "ws", Host: addr, Path: "/console"}).String(), origin: (&url.URL{Scheme: "http", Host: addr}).String(), password: secret, writes: make(chan struct{}, 1)}, nil
}

func (r *runnerConsole) run(ctx context.Context) {
	// Do not use environment proxies or follow redirects with the runner credential.
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	delay := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		r.readSession(ctx, client)
		if time.Since(started) >= 30*time.Second {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, 15*time.Second)
	}
}

func (r *runnerConsole) readSession(ctx context.Context, client *http.Client) {
	dialCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	c, resp, err := websocket.Dial(dialCtx, r.endpoint, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{runnerProtocol, r.password}, HTTPHeader: http.Header{"Origin": {r.origin}}})
	cancel()
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return
	}
	defer c.CloseNow()
	// The pinned runner authenticates the offer but does not echo a selection.
	if selected := c.Subprotocol(); selected != "" && selected != runnerProtocol {
		return
	}
	c.SetReadLimit(runnerReadLimit)
	initial, done := context.WithTimeout(ctx, 5*time.Second)
	var msg runnerMessage
	err = wsjson.Read(initial, c, &msg)
	done()
	if err != nil || msg.Type != "logHistory" {
		return
	}
	r.mu.Lock()
	r.lines, r.bytes = nil, 0
	for _, b := range msg.Lines {
		var line string
		if json.Unmarshal(b, &line) == nil {
			r.appendLocked(line)
			continue
		}
		var entry struct {
			Data string `json:"data"`
			Line string `json:"line"`
		}
		if json.Unmarshal(b, &entry) == nil {
			if entry.Data != "" {
				r.appendLocked(entry.Data)
			} else if entry.Line != "" {
				r.appendLocked(entry.Line)
			}
		}
	}
	r.conn = c
	r.mu.Unlock()
	defer func() { r.mu.Lock(); r.conn = nil; r.mu.Unlock() }()
	for {
		msg = runnerMessage{}
		if err := wsjson.Read(ctx, c, &msg); err != nil {
			return
		}
		if msg.Type == "stdout" || msg.Type == "stderr" {
			r.mu.Lock()
			if line := r.appendLocked(msg.Data); line != "" {
				for sub := range r.watchers {
					select {
					case sub <- line:
					default:
						close(sub)
						delete(r.watchers, sub)
					}
				}
			}
			r.mu.Unlock()
		}
	}
}

func (r *runnerConsole) appendLocked(line string) string {
	if r.password != "" {
		line = strings.ReplaceAll(line, r.password, "[redacted]")
	}
	// Runner output is Minecraft-controlled; do not send raw terminal control codes.
	line = strings.Map(func(c rune) rune {
		if c == '\t' || !unicode.IsControl(c) {
			return c
		}
		return -1
	}, line)
	if line == "" {
		return ""
	}
	if len(line) > 4096 {
		line = strings.ToValidUTF8(line[:4096], "")
	}
	for len(r.lines) >= runnerHistoryLines || r.bytes+len(line) > runnerHistoryBytes {
		r.bytes -= len(r.lines[0])
		copy(r.lines, r.lines[1:])
		r.lines[len(r.lines)-1] = ""
		r.lines = r.lines[:len(r.lines)-1]
	}
	r.lines = append(r.lines, line)
	r.bytes += len(line)
	return line
}

func (r *runnerConsole) subscribe() (chan string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.watchers) >= 8 {
		return nil, false
	}
	if r.watchers == nil {
		r.watchers = make(map[chan string]struct{})
	}
	ch := make(chan string, 16)
	r.watchers[ch] = struct{}{}
	return ch, true
}

func (r *runnerConsole) unsubscribe(ch chan string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.watchers[ch]; ok {
		delete(r.watchers, ch)
		close(ch)
	}
}

func (r *runnerConsole) history(limit int) ([]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines[max(0, len(r.lines)-limit):]...), r.conn != nil
}

func (r *runnerConsole) send(command string) error {
	if strings.TrimSpace(command) == "" || len(command) > 1024 || strings.ContainsFunc(command, unicode.IsControl) {
		return errors.New("enter one nonempty console command, at most 1024 bytes")
	}
	select {
	case r.writes <- struct{}{}:
		defer func() { <-r.writes }()
	default:
		return errors.New("console busy; command not sent")
	}
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	if conn == nil {
		return errors.New("runner unavailable; command not sent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, conn, runnerMessage{Type: "stdin", Data: command}); err != nil {
		return errors.New("delivery uncertain; command was not retried")
	}
	return nil
}
