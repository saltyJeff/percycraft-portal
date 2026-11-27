package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/net/CFB8"
	pk "github.com/mj41/go-mc26/net/packet"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func TestRememberedExpiryAndRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	now := time.Now().UTC().Truncate(time.Second)
	id := [16]byte{1}
	period, err := authPeriod("30d")
	if err != nil || period != 30*24*time.Hour {
		t.Fatalf("period: %v %v", period, err)
	}
	for i, hash := range []string{"first", "first", "second", "first"} {
		a, err := openRemembered(path, []byte(hash), period)
		if err != nil {
			t.Fatal(err)
		}
		switch i {
		case 0:
			if err := a.grant(id, "Player", now); err != nil {
				t.Fatal(err)
			}
		case 1:
			if !a.allows(id, now.Add(period-time.Nanosecond)) || a.allows(id, now.Add(period)) || a.allows(id, now.Add(-time.Second)) || a.allows([16]byte{2}, now) {
				t.Fatal("incorrect expiration or identity")
			}
		default:
			if a.allows(id, now) {
				t.Fatal("password rotation resurrected a grant")
			}
		}
		if err := a.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRememberedListAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	now := time.Now().UTC()
	a, err := openRemembered(path, nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := byte(1); i <= 25; i++ {
		wg.Go(func() {
			if err := a.grant([16]byte{i}, "Player"+strconv.Itoa(int(i)), now); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	entries, err := a.list()
	if err != nil || len(entries) != 25 {
		t.Fatalf("list: %d, %v", len(entries), err)
	}
	var table bytes.Buffer
	runRememberedCommand(&table, a, "auth-list", "")
	if strings.Count(table.String(), "\n") != 26 || !strings.Contains(table.String(), "Username") {
		t.Fatal(table.String())
	}
	for i, entry := range entries {
		if entry.ID != uint64(i+1) || entry.Username == "" {
			t.Fatalf("unexpected row: %+v", entry)
		}
	}
	entry, ok := a.lookup([16]byte{1}, now)
	if !ok {
		t.Fatal("missing record for Player1")
	}
	if err := a.revoke(strconv.FormatUint(entry.ID, 10)); err != nil {
		t.Fatal(err)
	}
	if a.allows([16]byte{1}, now) || !a.allows([16]byte{2}, now.Add(time.Hour)) {
		t.Fatal("individual revocation affected the wrong records")
	}
	if err := a.revoke(""); err != nil {
		t.Fatal(err)
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a, err = openRemembered(path, nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if a.allows([16]byte{2}, now) {
		t.Fatal("bulk revocation did not persist")
	}
}

func TestRememberedMigratesLegacyRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	a, err := openRemembered(path, nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	id := [16]byte{5}
	now := time.Now().UTC()
	if err := a.db.Update(func(tx *bolt.Tx) error {
		meta := tx.Bucket(authMeta)
		if err := meta.Delete(authRecordVersion); err != nil {
			return err
		}
		if err := putCount(meta, 1); err != nil {
			return err
		}
		value := binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
		value = binary.BigEndian.AppendUint32(value, uint32(now.Nanosecond()))
		return tx.Bucket(authAccounts).Put(id[:], value)
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a, err = openRemembered(path, nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	entry, ok := a.lookup(id, now)
	if !ok || entry.ID != 1 || entry.Username != "" || !entry.At.Equal(now.Truncate(time.Second)) {
		t.Fatalf("bad migration: %+v", entry)
	}
	if err := a.noteUsername(id, "NewName", entry.ID); err != nil {
		t.Fatal(err)
	}
	updated, ok := a.lookup(id, now)
	if !ok || updated.ID != entry.ID || updated.Username != "NewName" || !updated.At.Equal(now.Truncate(time.Second)) {
		t.Fatalf("bad update: %+v", updated)
	}
}

func TestRememberedCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	if err := os.WriteFile(path, []byte("invalid database"), 0600); err != nil {
		t.Fatal(err)
	}
	if a, err := openRemembered(path, nil, -1); err == nil {
		a.db.Close()
		t.Fatal("corrupt database accepted")
	}
}

func seedRememberedRecords(t *testing.T, a *rememberedAuth, count int, at time.Time) {
	t.Helper()
	if err := a.db.Update(func(tx *bolt.Tx) error {
		users, meta := tx.Bucket(authAccounts), tx.Bucket(authMeta)
		for i := 1; i <= count; i++ {
			id, err := nextAuthID(meta)
			if err != nil {
				return err
			}
			var key [16]byte
			binary.BigEndian.PutUint16(key[:], uint16(i))
			val := binary.BigEndian.AppendUint64(nil, uint64(at.Unix()))
			val = binary.BigEndian.AppendUint64(val, id)
			val = append(val, fmt.Sprintf("P%d", i)...)
			if err := users.Put(key[:], val); err != nil {
				return err
			}
		}
		return putCount(meta, count)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRememberedSecurityAndLimits(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	hash, err := bcrypt.GenerateFromPassword([]byte("phase5-secret-pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "authorization.db")
	a, err := openRemembered(path, hash, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Verify invalid and future-dated records fail closed.
	badCases := []struct {
		name string
		key  [16]byte
		val  []byte
	}{
		{"future", [16]byte{10}, append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, uint64(now.Add(10*time.Second).Unix())), 100), "Future"...)},
		{"zero-time", [16]byte{11}, append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, 0), 101), "ZeroTime"...)},
		{"year-10000", [16]byte{12}, append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, 253402300800), 102), "Year10k"...)},
		{"truncated", [16]byte{13}, []byte{1, 2, 3}},
		{"zero-id", [16]byte{14}, append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, uint64(now.Unix())), 0), "ZeroID"...)},
		{"bad-username", [16]byte{15}, append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, uint64(now.Unix())), 103), "bad name!"...)},
	}
	if err := a.db.Update(func(tx *bolt.Tx) error {
		users := tx.Bucket(authAccounts)
		for _, tc := range badCases {
			if err := users.Put(tc.key[:], tc.val); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range badCases {
		if a.allows(tc.key, now) {
			t.Fatalf("accepted invalid record %s", tc.name)
		}
	}
	// Clean bad records out before testing capacity and rollback.
	if err := a.revoke(""); err != nil {
		t.Fatal(err)
	}

	if err := a.grant([16]byte{}, "Player", now); err == nil {
		t.Fatal("accepted empty UUID")
	}
	if err := a.grant([16]byte{1}, "bad name!", now); err == nil {
		t.Fatal("accepted invalid username")
	}
	if err := a.grant([16]byte{1}, "Player", time.Unix(0, 0)); err == nil {
		t.Fatal("accepted zero timestamp")
	}
	if err := a.grant([16]byte{1}, "Player", time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("accepted post-9999 timestamp")
	}

	// Verify capacity enforcement (2048 cap, update existing succeeds, revoke frees slot).
	seedRememberedRecords(t, a, maxRemembered-2, now)
	id2047 := [16]byte{0xaa, 0x01}
	id2048 := [16]byte{0xaa, 0x02}
	id2049 := [16]byte{0xaa, 0x03}
	if err := a.grant(id2047, "Cap2047", now); err != nil {
		t.Fatalf("grant 2047: %v", err)
	}
	if err := a.grant(id2048, "Cap2048", now); err != nil {
		t.Fatalf("grant 2048: %v", err)
	}
	if err := a.grant(id2049, "Cap2049", now); !errors.Is(err, errAuthCapacity) {
		t.Fatalf("expected capacity error, got %v", err)
	}
	if a.allows(id2049, now) {
		t.Fatal("capacity rejection still authorized new account")
	}
	if err := a.grant(id2048, "Cap2048", now.Add(time.Second)); err != nil {
		t.Fatalf("updating existing record at capacity failed: %v", err)
	}
	if err := a.revoke("1"); err != nil {
		t.Fatalf("revoke at capacity: %v", err)
	}
	if err := a.grant(id2049, "Cap2049", now); err != nil {
		t.Fatalf("grant after revoke failed: %v", err)
	}

	// Verify interrupted write (aborted transaction) preserves committed state.
	if err := a.revoke(""); err != nil {
		t.Fatal(err)
	}
	committedID := [16]byte{0xbb, 0x01}
	if err := a.grant(committedID, "Committed", now); err != nil {
		t.Fatal(err)
	}
	_ = a.db.Update(func(tx *bolt.Tx) error {
		_ = tx.Bucket(authAccounts).Delete(committedID[:])
		_ = putCount(tx.Bucket(authMeta), 0)
		return errors.New("simulated interrupted write")
	})
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify passwords and bcrypt hash are absent from the persisted database file.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("phase5-secret-pw")) || bytes.Contains(raw, hash) {
		t.Fatal("password or bcrypt hash persisted in authorization database")
	}

	// Reopen and verify committed state survived aborted transaction.
	a, err = openRemembered(path, hash, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !a.allows(committedID, now) {
		t.Fatal("committed record lost after aborted transaction")
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify restrictive permissions on non-Windows platforms.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
		}
		for _, mode := range []os.FileMode{0644, 0640} {
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			if bad, err := openRemembered(path, hash, time.Hour); err == nil {
				bad.db.Close()
				t.Fatalf("opened database with permissive mode %o", mode)
			}
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Verify unwritable/missing-parent, directory, and oversized files fail cleanly.
	if bad, err := openRemembered(filepath.Join(dir, "missing-dir", "authorization.db"), hash, time.Hour); err == nil {
		bad.db.Close()
		t.Fatal("opened database in nonexistent directory")
	}
	if bad, err := openRemembered(dir, hash, time.Hour); err == nil {
		bad.db.Close()
		t.Fatal("opened directory as authorization database")
	}
	oversized := filepath.Join(dir, "oversized.db")
	if err := os.WriteFile(oversized, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(oversized, maxRememberedBytes+1); err != nil {
		t.Fatal(err)
	}
	if bad, err := openRemembered(oversized, hash, time.Hour); err == nil {
		bad.db.Close()
		t.Fatal("opened oversized authorization database")
	}
}

func TestRememberedConcurrentAuthAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	a, err := openRemembered(path, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()

	now := time.Now().UTC().Truncate(time.Second)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Go(func() {
			for i := 0; i < 20; i++ {
				slot := byte((worker*7+i)%12 + 1)
				id := [16]byte{slot}
				switch (worker + i) % 5 {
				case 0, 1:
					if err := a.grant(id, fmt.Sprintf("User%d", slot), now); err != nil {
						t.Error(err)
					}
				case 2:
					_ = a.allows(id, now)
				case 3:
					if i%10 == 3 {
						if err := a.revoke(""); err != nil {
							t.Error(err)
						}
					} else if err := a.revoke(hex.EncodeToString(id[:])); err != nil {
						t.Error(err)
					}
				case 4:
					if _, err := a.list(); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	wg.Wait()

	entries, err := a.list()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.View(func(tx *bolt.Tx) error {
		if count := countOf(tx.Bucket(authMeta)); count != len(entries) {
			t.Fatalf("metadata count %d != entries %d", count, len(entries))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type remoteAddrConn struct {
	net.Conn
	addr net.Addr
}

func (c remoteAddrConn) RemoteAddr() net.Addr { return c.addr }

func runRememberedNativeAttempt(t *testing.T, key *rsa.PrivateKey, hash []byte, remembered *rememberedAuth, uuid [16]byte, username, remoteIP, password string) (sawDialog, backendCalled bool, err error) {
	t.Helper()
	c, s := net.Pipe()
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	addr := &net.TCPAddr{IP: net.ParseIP(remoteIP), Port: 40000}
	secret := []byte("abcdefghijklmnop")
	done := make(chan error, 1)
	go func() {
		defer s.Close()
		done <- nativeLogin(context.Background(), remoteAddrConn{s, addr}, bufio.NewReader(s), externalProtocol, key, hash,
			func(_ context.Context, name, h string) (verifiedProfile, error) {
				pub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
				if name != username || h != serverHash(secret, pub) {
					return verifiedProfile{}, loginFailure
				}
				return verifiedProfile{id: uuid, name: name}, nil
			},
			func(net.Conn, *bufio.Reader, io.Writer, string, [16]byte, raw, nativeSkin) error {
				backendCalled = true
				return nil
			}, make(chan struct{}, 1), func() bool { return true }, remembered)
	}()

	if err := send(c, packetid.ServerboundLoginHello, pk.String(username), raw(make([]byte, 16))); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	id, p, err := readPacket(r, 1024)
	if err != nil || id != int(packetid.ClientboundLoginHello) {
		t.Fatalf("expected encryption request, got %d, %v", id, err)
	}
	if _, err := field(p, 0); err != nil {
		t.Fatal(err)
	}
	pub, err := field(p, 512)
	if err != nil {
		t.Fatal(err)
	}
	token, err := field(p, 32)
	if err != nil {
		t.Fatal(err)
	}
	if flag, err := p.ReadByte(); err != nil || flag != 1 || p.Len() != 0 {
		t.Fatal("expected online verification flag")
	}
	parsed, err := x509.ParsePKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	enc := func(v []byte) pk.ByteArray {
		out, err := rsa.EncryptPKCS1v15(rand.Reader, parsed.(*rsa.PublicKey), v)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if err := send(c, packetid.ServerboundLoginKey, enc(secret), enc(token)); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		t.Fatal(err)
	}
	in := bufio.NewReader(cipher.StreamReader{S: CFB8.NewCFB8Decrypt(block, secret), R: r})
	out := &cipher.StreamWriter{S: CFB8.NewCFB8Encrypt(block, secret), W: c}
	id, _, err = readPacket(in, 1024)
	if err != nil || id != int(packetid.ClientboundLoginLoginFinished) {
		t.Fatalf("expected encrypted login finish: %d, %v", id, err)
	}
	if err := send(out, packetid.ServerboundLoginLoginAcknowledged); err != nil {
		t.Fatal(err)
	}
	id, p, err = readPacket(in, 2048)
	if errors.Is(err, io.EOF) {
		return false, backendCalled, <-done
	}
	if err != nil || id != int(packetid.ClientboundConfigurationShowDialog) {
		t.Fatalf("expected dialog or handoff, got %d, %v", id, err)
	}
	sawDialog = true
	body, err := io.ReadAll(p)
	if err != nil {
		t.Fatal(err)
	}
	_, action, ok := strings.Cut(string(body), "percycraft:login/")
	if !ok || len(action) < 32 {
		t.Fatal("missing action nonce")
	}
	action = "percycraft:login/" + action[:32]
	payload := append([]byte{10, 8, 0, 8}, "password"...)
	payload = binary.BigEndian.AppendUint16(payload, uint16(len(password)))
	payload = append(payload, password...)
	payload = append(payload, 0)
	if err := send(out, packetid.ServerboundConfigurationCustomClickAction, pk.String(action), pk.ByteArray(payload)); err != nil {
		t.Fatal(err)
	}
	_, _, _ = readPacket(in, 1024)
	return sawDialog, backendCalled, <-done
}

func runSSHShellCommands(t *testing.T, client *ssh.Client, commands ...string) string {
	t.Helper()
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	stdin, err := session.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for _, cmd := range commands {
			_, _ = io.WriteString(stdin, cmd+"\n")
		}
		_, _ = io.WriteString(stdin, "exit\n")
		_ = stdin.Close()
	}()
	out, err := io.ReadAll(stdout)
	if err != nil {
		t.Fatal(err)
	}
	_ = session.Wait()
	return string(out)
}

func TestRememberedNativeAndSSHEndToEnd(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	playerHash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	playerHash2, err := bcrypt.GenerateFromPassword([]byte("test-rotated"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	adminHash, err := bcrypt.GenerateFromPassword([]byte("admin-test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	uuid1 := [16]byte{1, 2, 3, 4}
	uuid2 := [16]byte{5, 6, 7, 8}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "authorization.db")

	// 1. Native login persists grant; survives Percycraft restart (reopen DB).
	a, err := openRemembered(dbPath, playerHash, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sawDialog, backendCalled, err := runRememberedNativeAttempt(t, key, playerHash, a, uuid1, "Alice", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("first native login: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a, err = openRemembered(dbPath, playerHash, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Same verified account from a different IP skips the dialog.
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, a, uuid1, "Alice", "203.0.113.2", "")
	if err != nil || sawDialog || !backendCalled {
		t.Fatalf("reopened/different-IP login: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}

	// 3. Different account from the same IP still requires password authentication.
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, a, uuid2, "Bob", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("second account same IP: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}

	// 4. SSH login (player and admin) does not modify native authorization database,
	//    and player cannot run admin auth commands.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	activeAdminHash := adminHash
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		switch Role(c.User()) {
		case RolePlayer:
			if bcrypt.CompareHashAndPassword(playerHash, p) == nil {
				return nil, nil
			}
		case RoleAdmin:
			if bcrypt.CompareHashAndPassword(activeAdminHash, p) == nil {
				return nil, nil
			}
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go handleSSHConnection(c, cfg, "0", "127.0.0.1:1", nil, nil, a, nil)
		}
	}()
	dialSSH := func(user, pass string) *ssh.Client {
		rawConn, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { rawConn.Close() })
		_ = rawConn.SetDeadline(time.Now().Add(10 * time.Second))
		c, ch, req, err := ssh.NewClientConn(rawConn, l.Addr().String(), &ssh.ClientConfig{
			User: user, Auth: []ssh.AuthMethod{ssh.Password(pass)}, HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
		})
		if err != nil {
			t.Fatal(err)
		}
		client := ssh.NewClient(c, ch, req)
		t.Cleanup(func() { client.Close() })
		return client
	}

	beforeSSH, err := a.list()
	if err != nil || len(beforeSSH) != 2 {
		t.Fatalf("expected 2 entries before SSH: %d, %v", len(beforeSSH), err)
	}
	playerOut := runSSHShellCommands(t, dialSSH("player", "test"), "auth-list", "auth-revoke 1", "auth-revoke-all confirm")
	if strings.Contains(playerOut, "Alice") || !strings.Contains(playerOut, "Unknown command") {
		t.Fatalf("player SSH could access auth commands: %s", playerOut)
	}
	adminClient := dialSSH("admin", "admin-test")
	afterSSH, err := a.list()
	if err != nil || len(afterSSH) != 2 || !afterSSH[0].At.Equal(beforeSSH[0].At) || !afterSSH[1].At.Equal(beforeSSH[1].At) {
		t.Fatalf("SSH authentication modified remembered DB: %+v vs %+v", beforeSSH, afterSSH)
	}

	// 5. Admin TUI auth-list, individual auth-revoke, and confirmed auth-revoke-all.
	adminOut := runSSHShellCommands(t, adminClient,
		"auth-list",
		"auth-revoke 1",
		"auth-revoke-all",
	)
	if !strings.Contains(adminOut, "Alice") || !strings.Contains(adminOut, hex.EncodeToString(uuid1[:])) || !strings.Contains(adminOut, beforeSSH[0].At.Format(time.RFC3339)) {
		t.Fatalf("auth-list output missing expected fields: %s", adminOut)
	}
	if !strings.Contains(adminOut, "Usage: auth-revoke-all confirm") {
		t.Fatalf("unconfirmed auth-revoke-all did not print usage: %s", adminOut)
	}

	// Revoked UUID 1 prompts again; UUID 2 remains remembered.
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, a, uuid1, "Alice", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("revoked account did not prompt: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, a, uuid2, "Bob", "198.51.100.1", "")
	if err != nil || sawDialog || !backendCalled {
		t.Fatalf("non-revoked account prompted unexpectedly: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}

	// Confirmed bulk revocation clears all remembered accounts.
	_ = runSSHShellCommands(t, adminClient, "auth-revoke-all confirm")
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, a, uuid2, "Bob", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("bulk-revoked account did not prompt: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}

	// 6. Changing only admin password preserves player authorization; changing player password invalidates it.
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	activeAdminHash = playerHash2 // admin password rotated, playerHash unchanged
	a, err = openRemembered(dbPath, playerHash, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, a, uuid2, "Bob", "198.51.100.1", "")
	if err != nil || sawDialog || !backendCalled {
		t.Fatalf("admin password change invalidated player grant: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a, err = openRemembered(dbPath, playerHash2, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash2, a, uuid2, "Bob", "198.51.100.1", "test-rotated")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("player password change did not invalidate grant: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}

	// 7. Refresh period 0 requires authentication every time.
	p0, err := authPeriod("0")
	if err != nil || p0 != 0 {
		t.Fatalf("authPeriod(0): %v, %v", p0, err)
	}
	zeroDB, err := openRemembered(filepath.Join(dir, "zero.db"), playerHash, p0)
	if err != nil {
		t.Fatal(err)
	}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, zeroDB, uuid1, "Alice", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("period 0 first login: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, zeroDB, uuid1, "Alice", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("period 0 second login did not prompt: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	_ = zeroDB.db.Close()

	// 8. Refresh period never remembers indefinitely until revoked; expiry re-prompts end to end.
	pNever, err := authPeriod("never")
	if err != nil || pNever >= 0 {
		t.Fatalf("authPeriod(never): %v, %v", pNever, err)
	}
	neverDB, err := openRemembered(filepath.Join(dir, "never.db"), playerHash, pNever)
	if err != nil {
		t.Fatal(err)
	}
	if err := neverDB.grant(uuid1, "Alice", time.Now().UTC().Truncate(time.Second)); err != nil {
		t.Fatal(err)
	}
	if !neverDB.allows(uuid1, time.Now().UTC().Add(10*365*24*time.Hour)) {
		t.Fatal("period never expired prematurely")
	}
	_ = neverDB.db.Close()

	expDB, err := openRemembered(filepath.Join(dir, "expiry.db"), playerHash, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	expiredAt := time.Now().UTC().Add(-5 * time.Second).Truncate(time.Second)
	if err := expDB.grant(uuid1, "Alice", expiredAt); err != nil {
		t.Fatal(err)
	}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, expDB, uuid1, "Alice", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("expired grant did not re-prompt: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	entries, err := expDB.list()
	if err != nil || len(entries) != 1 || !entries[0].At.After(expiredAt) {
		t.Fatalf("expired grant timestamp not updated: %+v, %v", entries, err)
	}
	_ = expDB.db.Close()

	// 9. Capacity policy in nativeLogin does not create unauthorized grants.
	capDB, err := openRemembered(filepath.Join(dir, "cap.db"), playerHash, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer capDB.db.Close()
	seedRememberedRecords(t, capDB, maxRemembered, time.Now().UTC().Truncate(time.Second))
	overflowID := [16]byte{0xee, 0x01}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, capDB, overflowID, "Overflow", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("at-capacity login failed: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
	sawDialog, backendCalled, err = runRememberedNativeAttempt(t, key, playerHash, capDB, overflowID, "Overflow", "198.51.100.1", "test")
	if err != nil || !sawDialog || !backendCalled {
		t.Fatalf("at-capacity second login skipped dialog: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
	}
}

func TestRememberedRepeatedReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	now := time.Now().UTC().Truncate(time.Second)
	for i := 1; i <= 10; i++ {
		a, err := openRemembered(path, []byte("hash"), time.Hour)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if err := a.grant([16]byte{byte(i)}, fmt.Sprintf("Reopen%d", i), now); err != nil {
			t.Fatalf("grant %d: %v", i, err)
		}
		entries, err := a.list()
		if err != nil || len(entries) != i {
			t.Fatalf("cycle %d: got %d entries (%v)", i, len(entries), err)
		}
		if err := a.db.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
}

func FuzzRememberedDecode(f *testing.F) {
	now := uint64(time.Now().Unix())
	valid := append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, now), 1), "Steve"...)
	f.Add(valid)
	f.Add([]byte{})
	f.Add([]byte{1, 2, 3})
	f.Add(binary.BigEndian.AppendUint64(nil, now))
	f.Add(binary.BigEndian.AppendUint64(nil, 253402300800))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = decodeAuthTime(data)
		entry, ok := decodeAuthRecord(data)
		if ok && (entry.ID == 0 || entry.At.IsZero() || (entry.Username != "" && !validName.MatchString(entry.Username))) {
			t.Fatalf("decodeAuthRecord accepted invalid entry: %+v", entry)
		}
	})
}
