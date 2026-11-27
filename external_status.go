package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const externalProtocol = 777

var invalidStatus = errors.New("invalid Minecraft status packet")

type replayConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c replayConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// SSH clients may wait for the server's banner. Preserve any bytes already read.
func detectExternal(c net.Conn, r *bufio.Reader) (ssh bool, err error) {
	if err = c.SetReadDeadline(time.Now().Add(350 * time.Millisecond)); err != nil {
		return false, err
	}
	first, err := r.Peek(1)
	if err != nil {
		if e, ok := err.(net.Error); ok && e.Timeout() {
			return true, nil
		}
		return false, err
	}
	if first[0] != 'S' {
		return false, nil
	}
	for i := 2; i <= 4; i++ {
		b, e := r.Peek(i)
		if e != nil {
			return false, e
		}
		if !bytes.Equal(b, []byte("SSH-")[:i]) {
			return false, nil
		}
	}
	return true, nil
}

func statusVarInt(r io.ByteReader) (uint32, error) {
	var n uint32
	for i := 0; i < 5; i++ {
		b, e := r.ReadByte()
		if e != nil {
			return 0, e
		}
		if i == 4 && b > 15 {
			return 0, invalidStatus
		}
		n |= uint32(b&127) << (i * 7)
		if b < 128 {
			return n, nil
		}
	}
	return 0, invalidStatus
}
func statusAppendInt(p []byte, n uint32) []byte {
	for n >= 128 {
		p = append(p, byte(n)|128)
		n >>= 7
	}
	return append(p, byte(n))
}
func statusFrame(r *bufio.Reader, max uint32) ([]byte, error) {
	n, e := statusVarInt(r)
	if e != nil {
		return nil, e
	}
	if n == 0 || n > max {
		return nil, invalidStatus
	}
	b := make([]byte, n)
	_, e = io.ReadFull(r, b)
	return b, e
}
func sendStatusFrame(w io.Writer, p []byte) error {
	b := statusAppendInt(nil, uint32(len(p)))
	_, err := w.Write(append(b, p...))
	return err
}

func parseExternalHandshake(b []byte) (int32, uint32, bool) {
	r := bytes.NewReader(b)
	id, e := statusVarInt(r)
	if e != nil || id != 0 {
		return 0, 0, false
	}
	protocol, e := statusVarInt(r)
	if e != nil {
		return 0, 0, false
	}
	size, e := statusVarInt(r)
	if e != nil || size > 255 || uint32(r.Len()) < size+3 {
		return 0, 0, false
	}
	_, _ = r.Seek(int64(size)+2, io.SeekCurrent)
	state, e := statusVarInt(r)
	return int32(protocol), state, e == nil && r.Len() == 0
}

type publicStatus struct {
	Version     json.RawMessage `json:"version"`
	Description json.RawMessage `json:"description"`
	Players     struct {
		Online int `json:"online"`
		Max    int `json:"max"`
	} `json:"players"`
}
type portalStats struct {
	startedAt           time.Time
	activeSSH           atomic.Int64
	activeGameplay      atomic.Int64
	pendingDetections   atomic.Int64
	pendingAuths        atomic.Int64
	rejectedConnections atomic.Int64
	rejectedAuths       atomic.Int64
}

func newPortalStats() *portalStats {
	return &portalStats{startedAt: time.Now()}
}

type externalStatus struct {
	backend, motd  string
	mu             sync.Mutex
	expires        time.Time
	current        publicStatus
	reachable      bool
	reachableSince time.Time
	dashboard      *dashboard
	native         func(net.Conn, *bufio.Reader, int32)
	remembered     *rememberedAuth
	stats          *portalStats
}

func (s *externalStatus) response() []byte {
	status, _ := s.snapshot()
	payload, _ := json.Marshal(status)
	return payload
}

func (s *externalStatus) snapshot() (publicStatus, bool) {
	status, reachable, _ := s.observedStatus()
	return status, reachable
}

func (s *externalStatus) observedStatus() (publicStatus, bool, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.expires) {
		return s.current, s.reachable, s.reachableSince
	}
	status, err := s.query()
	if err != nil {
		status = publicStatus{Version: json.RawMessage(`{"name":"26.3","protocol":777}`)}
		status.Description, _ = json.Marshal(struct {
			Text string `json:"text"`
		}{s.motd})
	}
	now := time.Now()
	if err != nil {
		s.reachableSince = time.Time{}
	} else if s.reachableSince.IsZero() {
		s.reachableSince = now
	}
	s.current, s.reachable = status, err == nil
	s.expires = now.Add(2 * time.Second)
	return s.current, s.reachable, s.reachableSince
}

func (s *externalStatus) query() (status publicStatus, err error) {
	c, err := net.DialTimeout("tcp", s.backend, 500*time.Millisecond)
	if err != nil {
		return status, err
	}
	defer c.Close()
	if err = c.SetDeadline(time.Now().Add(750 * time.Millisecond)); err != nil {
		return status, err
	}
	handshake := statusAppendInt([]byte{0}, externalProtocol)
	handshake = append(handshake, 9)
	handshake = append(handshake, "localhost"...)
	handshake = append(handshake, 0x63, 0xdd, 1)
	if err = sendStatusFrame(c, handshake); err != nil {
		return status, err
	}
	if err = sendStatusFrame(c, []byte{0}); err != nil {
		return status, err
	}
	body, err := statusFrame(bufio.NewReader(c), 64<<10)
	if err != nil {
		return status, err
	}
	r := bytes.NewReader(body)
	id, err := statusVarInt(r)
	if err != nil || id != 0 {
		return status, invalidStatus
	}
	size, err := statusVarInt(r)
	if err != nil || int(size) != r.Len() {
		return status, invalidStatus
	}
	if err = json.NewDecoder(r).Decode(&status); err != nil {
		return status, err
	}
	if len(status.Version) == 0 || len(status.Description) == 0 {
		return status, invalidStatus
	}
	return status, nil
}

func (s *externalStatus) serve(c net.Conn, r *bufio.Reader) {
	if c.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		return
	}
	b, err := statusFrame(r, 512)
	if err != nil {
		return
	}
	protocol, state, ok := parseExternalHandshake(b)
	if !ok {
		return
	}
	if state == 2 && s.native != nil {
		s.native(c, r, protocol)
		return
	}
	if state != 1 {
		return
	}
	b, err = statusFrame(r, 9)
	if err != nil {
		return
	}
	if bytes.Equal(b, []byte{0}) {
		data := s.response()
		p := statusAppendInt([]byte{0}, uint32(len(data)))
		p = append(p, data...)
		if sendStatusFrame(c, p) != nil {
			return
		}
		b, err = statusFrame(r, 9)
		if err != nil {
			return
		}
	}
	if len(b) == 9 && b[0] == 1 {
		_ = sendStatusFrame(c, b)
	}
}
