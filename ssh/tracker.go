package main

import (
	"log/slog"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type userConnInfo struct {
	conn      ssh.Conn
	startTime time.Time
}

type ConnectionTracker struct {
	mu              sync.Mutex
	forwardingPorts map[string][]int
	activeConns     map[string]userConnInfo
	activeSessions  []ssh.Channel
}

func NewConnectionTracker() *ConnectionTracker {
	return &ConnectionTracker{
		forwardingPorts: make(map[string][]int),
		activeConns:     make(map[string]userConnInfo),
		activeSessions:  []ssh.Channel{},
	}
}

func (t *ConnectionTracker) RegisterConnection(username string, conn ssh.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if oldInfo, exists := t.activeConns[username]; exists {
		slog.Info("terminating previous connection for user", "username", username)
		oldInfo.conn.Close()
	}
	t.activeConns[username] = userConnInfo{
		conn:      conn,
		startTime: time.Now(),
	}
}

func (t *ConnectionTracker) UnregisterConnection(username string, conn ssh.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if current, exists := t.activeConns[username]; exists && current.conn == conn {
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

type UserStat struct {
	Username string
	Ports    []int
	Duration time.Duration
}

func (t *ConnectionTracker) GetUserStats() []UserStat {
	t.mu.Lock()
	defer t.mu.Unlock()

	var stats []UserStat
	for username, info := range t.activeConns {
		ports := t.forwardingPorts[username]
		if ports == nil {
			ports = []int{}
		}
		stats = append(stats, UserStat{
			Username: username,
			Ports:    ports,
			Duration: time.Since(info.startTime),
		})
	}
	return stats
}

func (t *ConnectionTracker) KickUser(username string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if info, exists := t.activeConns[username]; exists {
		slog.Info("kicking user by admin request", "username", username)
		info.conn.Close()
		delete(t.activeConns, username)
		return true
	}
	return false
}

var tracker = NewConnectionTracker()
