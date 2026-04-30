package main

import (
	"fmt"
	"sync"
)

type Connection struct {
	ID      string
	WriteCh chan string
}

var (
	connectionsMu sync.RWMutex
	connections   = make(map[string]*Connection)
)

func RegisterConnection(id string) *Connection {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	conn := &Connection{
		ID:      id,
		WriteCh: make(chan string, 20),
	}
	connections[id] = conn
	return conn
}

func UnregisterConnection(id string) {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	if conn, ok := connections[id]; ok {
		close(conn.WriteCh)
		delete(connections, id)
	}
}

func BroadcastStatus(msg string) {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()

	formatted := fmt.Sprintf("[Status] %s", msg)
	for _, conn := range connections {
		select {
		case conn.WriteCh <- formatted:
		default:
			// Skip if buffer is full
		}
	}
}

func NotifyConnection(id string, msg string) {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()

	if conn, ok := connections[id]; ok {
		formatted := fmt.Sprintf("[Portal] %s", msg)
		select {
		case conn.WriteCh <- formatted:
		default:
		}
	}
}

func GetConnection(id string) *Connection {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()
	return connections[id]
}
