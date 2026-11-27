package main

import (
	"bufio"
	"encoding/base64"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/data/version"
	pk "github.com/mj41/go-mc26/net/packet"
	"golang.org/x/crypto/ssh"
)

// Execute only inside the disposable Compose fixture's network namespace.
func TestOfflinePaperJoin(t *testing.T) {
	if os.Getenv("PHASE0_PROBE_PAPER") != "1" {
		t.Skip("requires the disposable Paper fixture")
	}
	c, err := net.DialTimeout("tcp4", paperAddress, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	joinPaper(t, c, "Phase0WireTest")
}

// Launched by the root module's test with an ephemeral trusted SSH host key.
func TestSSHPaperJoin(t *testing.T) {
	addr := os.Getenv("PHASE0_SSH_ADDRESS")
	if addr == "" {
		t.Skip("requires the Percycraft SSH fixture")
	}
	encodedKey, err := base64.StdEncoding.DecodeString(os.Getenv("PHASE0_SSH_HOST_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParsePublicKey(encodedKey)
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.DialTimeout("tcp4", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	if err := tcp.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	config := &ssh.ClientConfig{User: "player", Auth: []ssh.AuthMethod{ssh.Password("test")}, HostKeyCallback: ssh.FixedHostKey(key)}
	transport, channels, requests, err := ssh.NewClientConn(tcp, addr, config)
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(transport, channels, requests)
	defer client.Close()
	channel, err := client.Dial("tcp", "localhost:25565")
	if err != nil {
		t.Fatal(err)
	}
	defer channel.Close()
	joinPaper(t, channel, "Phase0SSHTest")
}

func joinPaper(t *testing.T, c io.ReadWriter, name string) {
	t.Helper()
	write := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write(send(c, 0, pk.VarInt(version.ProtocolVersion), pk.String("localhost"), pk.UnsignedShort(paperPort), pk.VarInt(2)))
	write(send(c, packetid.ServerboundLoginHello, pk.String(name), raw(make([]byte, 16))))
	r := bufio.NewReader(c)
	id, _, err := readPacket(r, 4096)
	if err != nil || id != int(packetid.ClientboundLoginLoginFinished) {
		t.Fatalf("expected uncompressed offline login success, got id=%d, err=%v", id, err)
	}
	write(send(c, packetid.ServerboundLoginLoginAcknowledged))
	waitForPaperPlay(t, r, c)
}

func waitForPaperPlay(t *testing.T, r *bufio.Reader, out io.Writer) {
	t.Helper()
	write := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	registries := 0
	for i := 0; i < 96; i++ {
		id, p, err := readPacket(r, 2<<20)
		if err != nil {
			t.Fatal(err)
		}
		switch id {
		case int(packetid.ClientboundConfigurationSelectKnownPacks):
			write(send(out, packetid.ServerboundConfigurationSelectKnownPacks, pk.VarInt(0)))
		case int(packetid.ClientboundConfigurationRegistryData):
			registries++
		case int(packetid.ClientboundConfigurationFinishConfiguration):
			if p.Len() != 0 || registries == 0 {
				t.Fatal("incomplete Paper configuration")
			}
			write(send(out, packetid.ServerboundConfigurationFinishConfiguration))
			id, _, err = readPacket(r, 2<<20)
			if err != nil || id != int(packetid.ClientboundPlayLogin) {
				t.Fatalf("expected first play login, got id=%d, err=%v", id, err)
			}
			for j := 0; j < 256; j++ {
				id, _, err := readPacket(r, 2<<20)
				if err != nil {
					t.Fatalf("read play data: %v", err)
				}
				if id == int(packetid.ClientboundPlayLevelChunkWithLight) {
					t.Logf("Paper entered play after %d registry packets and streamed a chunk", registries)
					return
				}
			}
			t.Fatal("Paper did not send a chunk")
		case int(packetid.ClientboundConfigurationDisconnect):
			t.Fatal("Paper rejected offline login")
		}
	}
	t.Fatal("Paper did not finish configuration")
}
