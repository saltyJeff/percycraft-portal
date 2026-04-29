package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func main() {
	var serverPath string
	flag.StringVar(&serverPath, "server-path", "", "Path to server directory")
	flag.Parse()

	if serverPath == "" {
		log.Fatal("--server-path is required")
	}

	propsPath := filepath.Join(serverPath, "percycraft.properties")
	props, err := loadProperties(propsPath)
	if err != nil {
		log.Fatalf("failed to load properties: %v", err)
	}

	port := props["port"]
	if port == "" {
		log.Fatal("missing required property: port")
	}

	adminUser := props["admin-user"]
	if adminUser == "" {
		log.Fatal("missing required property: admin-user")
	}

	adminPasswordHash := props["admin-password"]
	if adminPasswordHash == "" {
		log.Fatal("missing required property: admin-password")
	}

	enrollmentPasswordHash := props["enrollment-password"]
	if enrollmentPasswordHash == "" {
		log.Fatal("missing required property: enrollment-password")
	}

	privKeyPath := props["ssh-host-private-key-path"]
	if privKeyPath == "" {
		log.Fatal("missing required property: ssh-host-private-key-path")
	}
	if !filepath.IsAbs(privKeyPath) {
		privKeyPath = filepath.Join(serverPath, privKeyPath)
	}

	pubKeyPath := props["ssh-host-public-key-path"]
	if pubKeyPath == "" {
		log.Fatal("missing required property: ssh-host-public-key-path")
	}
	if !filepath.IsAbs(pubKeyPath) {
		pubKeyPath = filepath.Join(serverPath, pubKeyPath)
	}

	if err := ensureKeys(privKeyPath, pubKeyPath); err != nil {
		log.Fatalf("failed to ensure keys: %v", err)
	}

	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			user := c.User()
			if user == adminUser {
				if adminPasswordHash == "" {
					return nil, fmt.Errorf("admin password not configured")
				}
				err := bcrypt.CompareHashAndPassword([]byte(adminPasswordHash), pass)
				if err == nil {
					return &ssh.Permissions{
						Extensions: map[string]string{
							"role": "admin",
						},
					}, nil
				}
			} else if user == "enroll" {
				if enrollmentPasswordHash == "" {
					return nil, fmt.Errorf("enrollment password not configured")
				}
				err := bcrypt.CompareHashAndPassword([]byte(enrollmentPasswordHash), pass)
				if err == nil {
					return &ssh.Permissions{
						Extensions: map[string]string{
							"role": "enroll",
						},
					}, nil
				}
			}
			return nil, fmt.Errorf("invalid credentials")
		},
	}

	privateBytes, err := os.ReadFile(privKeyPath)
	if err != nil {
		log.Fatalf("failed to read private key: %v", err)
	}

	private, err := ssh.ParsePrivateKey(privateBytes)
	if err != nil {
		log.Fatalf("failed to parse private key: %v", err)
	}

	config.AddHostKey(private)

	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		log.Fatalf("failed to listen on port %s: %v", port, err)
	}
	log.Printf("SSH server listening on port %s...", port)

	for {
		nConn, err := listener.Accept()
		if err != nil {
			log.Printf("failed to accept incoming connection: %v", err)
			continue
		}

		go handleConnection(nConn, config)
	}
}

func handleConnection(nConn net.Conn, config *ssh.ServerConfig) {
	sshConn, chans, reqs, err := ssh.NewServerConn(nConn, config)
	if err != nil {
		return
	}

	go ssh.DiscardRequests(reqs)

	role := sshConn.Permissions.Extensions["role"]

	for newChannel := range chans {
		if newChannel.ChannelType() == "direct-tcpip" {
			if role == "admin" {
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

				if payload.DestPort == 25565 {
					go handleForward(newChannel, payload.DestAddr, payload.DestPort)
				} else {
					newChannel.Reject(ssh.Prohibited, "only port 25565 is allowed")
				}
			} else {
				newChannel.Reject(ssh.Prohibited, "port forwarding not allowed")
			}
		} else if newChannel.ChannelType() == "session" {
			ch, reqs, err := newChannel.Accept()
			if err != nil {
				continue
			}
			go handleSession(ch, reqs)
		} else {
			newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
		}
	}
}

func handleForward(newChan ssh.NewChannel, destAddr string, destPort uint32) {
	target := net.JoinHostPort(destAddr, strconv.Itoa(int(destPort)))
	conn, err := net.Dial("tcp", target)
	if err != nil {
		newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}

	ch, reqs, err := newChan.Accept()
	if err != nil {
		conn.Close()
		return
	}

	go ssh.DiscardRequests(reqs)

	go func() {
		defer ch.Close()
		defer conn.Close()
		io.Copy(ch, conn)
	}()
	go func() {
		defer ch.Close()
		defer conn.Close()
		io.Copy(conn, ch)
	}()
}

func handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		switch req.Type {
		case "shell", "exec":
			req.Reply(true, nil)
			ch.Write([]byte("Welcome to Percycraft SSH Portal\n"))
			io.Copy(io.Discard, ch)
			return
		case "pty-req", "env":
			req.Reply(true, nil)
		default:
			req.Reply(false, nil)
		}
	}
}

func loadProperties(path string) (map[string]string, error) {
	props := make(map[string]string)
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			props[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	return props, scanner.Err()
}

func ensureKeys(privPath, pubPath string) error {
	if _, err := os.Stat(privPath); err == nil {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(privPath), 0755); err != nil {
		return err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}

	privBytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}

	privPem := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: privBytes,
	})

	if err := os.WriteFile(privPath, privPem, 0600); err != nil {
		return err
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return err
	}

	pubBytes := ssh.MarshalAuthorizedKey(sshPub)
	if err := os.WriteFile(pubPath, pubBytes, 0644); err != nil {
		return err
	}

	return nil
}
