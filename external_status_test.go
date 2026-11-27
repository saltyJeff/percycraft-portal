package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestExternalStatusPreservesMOTDAndCounts(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	done := make(chan error, 1)
	go func() {
		c, err := backend.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(time.Second))
		r := bufio.NewReader(c)
		if _, err = statusFrame(r, 512); err == nil {
			_, err = statusFrame(r, 9)
		}
		if err == nil {
			data := []byte(`{"version":{"name":"Paper","protocol":777},"description":{"text":"Custom \u2603","color":"aqua"},"players":{"online":7,"max":20,"sample":[{"name":"private"}]}}`)
			err = sendStatusFrame(c, append(statusAppendInt([]byte{0}, uint32(len(data))), data...))
		}
		done <- err
	}()
	s := &externalStatus{backend: backend.Addr().String(), motd: "Fallback"}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	if err := client.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	go s.serve(server, bufio.NewReader(server))
	if err := sendStatusFrame(client, []byte{0, 0x89, 6, 1, 'x', 0x63, 0xdd, 1}); err != nil {
		t.Fatal(err)
	}
	if err := sendStatusFrame(client, []byte{0}); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(client)
	b, err := statusFrame(r, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewReader(b[1:])
	_, err = statusVarInt(body)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	var status publicStatus
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatal(err)
	}
	if status.Players.Online != 7 || status.Players.Max != 20 || !strings.Contains(string(status.Description), `"color":"aqua"`) || strings.Contains(string(data), "private") {
		t.Fatalf("unexpected status: %s", data)
	}
	nonce := []byte{1, 1, 2, 3, 4, 5, 6, 7, 8}
	if err := sendStatusFrame(client, nonce); err != nil {
		t.Fatal(err)
	}
	got, err := statusFrame(r, 9)
	if err != nil || !bytes.Equal(got, nonce) {
		t.Fatalf("pong = %x, %v", got, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	backend.Close()
	offline := (&externalStatus{backend: backend.Addr().String(), motd: "Fallback \"MOTD\""}).response()
	if err := json.Unmarshal(offline, &status); err != nil || status.Players.Online != 0 || !strings.Contains(string(status.Description), `Fallback \"MOTD\"`) {
		t.Fatalf("bad offline response: %s (%v)", offline, err)
	}
}

func TestExternalDetectorPreservesSSHBytes(t *testing.T) {
	c, s := net.Pipe()
	defer c.Close()
	defer s.Close()
	banner := []byte("SSH-2.0-test\r\n")
	go func() {
		for _, b := range banner {
			if _, err := c.Write([]byte{b}); err != nil {
				return
			}
		}
	}()
	r := bufio.NewReaderSize(s, 512)
	isSSH, err := detectExternal(s, r)
	if err != nil || !isSSH {
		t.Fatalf("SSH not detected: %v", err)
	}
	got := make([]byte, len(banner))
	if _, err := io.ReadFull(replayConn{Conn: s, reader: r}, got); err != nil || !bytes.Equal(got, banner) {
		t.Fatalf("replay = %q, %v", got, err)
	}
}

type stubReaderConn struct {
	net.Conn
	r *bytes.Reader
}

func (c *stubReaderConn) Read(p []byte) (int, error)      { return c.r.Read(p) }
func (c *stubReaderConn) SetReadDeadline(time.Time) error { return nil }

func FuzzExternalProtocolDetection(f *testing.F) {
	for _, seed := range [][]byte{
		[]byte("SSH-2.0-OpenSSH_9.0\r\n"),
		[]byte("S"),
		[]byte("SSH"),
		{0, 0x89, 6, 1, 'x', 0x63, 0xdd, 1},
		{0, 0x89, 6, 1, 'x', 0x63, 0xdd, 2},
		{0xff, 0xff, 0xff, 0xff, 8},
		{},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r := bufio.NewReaderSize(&stubReaderConn{r: bytes.NewReader(data)}, 512)
		_, _ = detectExternal(&stubReaderConn{r: bytes.NewReader(data)}, r)
		frame, err := statusFrame(bufio.NewReader(bytes.NewReader(data)), 512)
		if err == nil && len(frame) > 512 {
			t.Fatalf("statusFrame exceeded bound: %d", len(frame))
		}
		_, _, _ = parseExternalHandshake(data)
	})
}
