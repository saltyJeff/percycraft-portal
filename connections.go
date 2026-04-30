package main

import (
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

func GetConnection(id string) *Connection {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()
	return connections[id]
}

func BroadcastMsg(msg string) {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()
	for _, conn := range connections {
		conn.SendNotification(msg)
	}
}

func SendMsg(id string, msg string) {
	if conn := GetConnection(id); conn != nil {
		conn.SendNotification(msg)
	}
}

func (c *Connection) SendNotification(msg string) {
	if c == nil {
		return
	}
	select {
	case c.WriteCh <- msg:
	default:
		// Drop message if buffer is full to avoid blocking
	}
}
