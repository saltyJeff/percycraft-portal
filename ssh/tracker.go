package main

import (
	"log/slog"
	"sync"

	"golang.org/x/crypto/ssh"
)

type ConnectionTracker struct {
	mu              sync.Mutex
	forwardingPorts map[string][]int
	activeConns     map[string]ssh.Conn
	activeSessions  []ssh.Channel
}

func NewConnectionTracker() *ConnectionTracker {
	return &ConnectionTracker{
		forwardingPorts: make(map[string][]int),
		activeConns:     make(map[string]ssh.Conn),
		activeSessions:  []ssh.Channel{},
	}
}

func (t *ConnectionTracker) RegisterConnection(username string, conn ssh.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if oldConn, exists := t.activeConns[username]; exists {
		slog.Info("terminating previous connection for user", "username", username)
		oldConn.Close()
	}
	t.activeConns[username] = conn
}

func (t *ConnectionTracker) UnregisterConnection(username string, conn ssh.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if current, exists := t.activeConns[username]; exists && current == conn {
		delete(t.activeConns, username)
	}
}

func (t *ConnectionTracker) AddForwardingPort(username string, port int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.forwardingPorts[username] = append(t.forwardingPorts[username], port)
}

func (t *ConnectionTracker) RemoveForwardingPort(username string, port int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ports := t.forwardingPorts[username]
	for i, p := range ports {
		if p == port {
			t.forwardingPorts[username] = append(ports[:i], ports[i+1:]...)
			break
		}
	}
	if len(t.forwardingPorts[username]) == 0 {
		delete(t.forwardingPorts, username)
	}
}

func (t *ConnectionTracker) RegisterSession(ch ssh.Channel) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.activeSessions = append(t.activeSessions, ch)
}

func (t *ConnectionTracker) UnregisterSession(ch ssh.Channel) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, session := range t.activeSessions {
		if session == ch {
			t.activeSessions = append(t.activeSessions[:i], t.activeSessions[i+1:]...)
			break
		}
	}
}

func (t *ConnectionTracker) Broadcast(msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ch := range t.activeSessions {
		ch.Write([]byte(msg))
	}
}

var tracker = NewConnectionTracker()
