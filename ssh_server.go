package main

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"

	"golang.org/x/crypto/ssh"
)

func handleConnection(nConn net.Conn, config *ssh.ServerConfig, sshPort string) {
	id := nConn.RemoteAddr().String()
	RegisterConnection(id)
	defer UnregisterConnection(id)

	sshConn, chans, reqs, err := ssh.NewServerConn(nConn, config)
	if err != nil {
		nConn.Close()
		return
	}
	defer sshConn.Close()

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

	role := sshConn.Permissions.Extensions["role"]

	for newChannel := range chans {
		if newChannel.ChannelType() == "direct-tcpip" {
			if role == "admin" || role == "player" {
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

				if validate_forward_connection(role, payload.DestAddr, payload.DestPort) {
					go handleForward(id, newChannel, payload.DestAddr, payload.DestPort)
				} else {
					newChannel.Reject(ssh.Prohibited, fmt.Sprintf("forwarding to %s:%d is prohibited", payload.DestAddr, payload.DestPort))
				}
			} else {
				newChannel.Reject(ssh.Prohibited, "port forwarding not allowed")
			}
		} else if newChannel.ChannelType() == "session" {
			ch, reqs, err := newChannel.Accept()
			if err != nil {
				continue
			}
			go handleSession(id, ch, reqs, role, sshConn.User(), sshPort)
		} else {
			newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
		}
	}
}

func handleForward(connID string, newChan ssh.NewChannel, destAddr string, destPort uint32) {
	target := net.JoinHostPort(destAddr, strconv.Itoa(int(destPort)))
	conn, err := net.Dial("tcp", target)
	if err != nil {
		newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer conn.Close()

	ch, reqs, err := newChan.Accept()
	if err != nil {
		return
	}
	defer ch.Close()

	if conn := GetConnection(connID); conn != nil {
		select {
		case conn.WriteCh <- fmt.Sprintf("[Portal] Port forward to %d established", destPort):
		default:
		}
	}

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

	if conn := GetConnection(connID); conn != nil {
		select {
		case conn.WriteCh <- fmt.Sprintf("[Portal] Port forward to %d closed", destPort):
		default:
		}
	}
}

func handleSession(connID string, ch ssh.Channel, reqs <-chan *ssh.Request, role string, username string, sshPort string) {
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
			if role == "admin" {
				runAdminTUI(connID, ch)
				return
			} else {
				ch.Write([]byte("Welcome to Percycraft SSH Portal\r\n"))

				if MCManager.IsRunning() {
					ch.Write([]byte(fmt.Sprintf("Minecraft server is RUNNING (Uptime: %s)\r\n", MCManager.GetUptime())))
				} else {
					ch.Write([]byte("Minecraft server is STOPPED\r\n"))
				}

				ch.Write([]byte("Session active for port forwarding.\r\n"))
				ch.Write([]byte("-----------------------------------------------------------------\r\n"))
				ch.Write([]byte("Waiting for you to open a port forward...\r\n"))
				ch.Write([]byte("If you didn't run this session with -L, make sure to exit and do so.\r\n"))
				ch.Write([]byte(fmt.Sprintf("Command: ssh -L %d:localhost:%d %s@<this-ip> -p %s\r\n", MINECRAFT_PORT, MINECRAFT_PORT, username, sshPort)))
				ch.Write([]byte("Then point your Minecraft client to 'localhost'.\r\n"))
				ch.Write([]byte("Press CTRL+C to close.\r\n"))
				ch.Write([]byte("-----------------------------------------------------------------\r\n"))

				connObj := GetConnection(connID)
				if connObj != nil {
					go func() {
						for msg := range connObj.WriteCh {
							ch.Write([]byte(fmt.Sprintf("\r\n%s\r\n", msg)))
						}
					}()
				}

				// Keep session open until client disconnects
				io.Copy(io.Discard, ch)
				return
			}
		default:
			req.Reply(false, nil)
		}
	}
}

func validate_forward_connection(role string, destAddr string, destPort uint32) bool {
	if destAddr != "localhost" && destAddr != "127.0.0.1" {
		slog.Warn("Rejected port forward: non-localhost destination", "destAddr", destAddr)
		return false
	}

	if role == "player" {
		if destPort == MINECRAFT_PORT {
			return true
		}
	} else if role == "admin" {
		if destPort == MINECRAFT_PORT || destPort == HTTP_PORT {
			return true
		}
	}

	slog.Warn("Rejected port forward: prohibited port for role", "role", role, "destPort", destPort)
	return false
}
