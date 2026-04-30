package main

import (
	"fmt"

	"golang.org/x/term"
)

// handleTUINotifications listens for background messages on the connection's WriteCh
// and writes them to the terminal. It stops when the done channel is closed.
func handleTUINotifications(t *term.Terminal, connObj *Connection, done chan struct{}) {
	if connObj == nil {
		return
	}
	go func() {
		for {
			select {
			case msg, ok := <-connObj.WriteCh:
				if !ok {
					return
				}
				// Write the message followed by a newline and carriage return
				fmt.Fprintf(t, "\r\n%s\r\n", msg)
			case <-done:
				return
			}
		}
	}()
}
