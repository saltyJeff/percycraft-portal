package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mj41/go-mc26/data/packetid"

	"github.com/mj41/go-mc26/net/CFB8"
	pk "github.com/mj41/go-mc26/net/packet"
	"golang.org/x/crypto/bcrypt"
)

func TestNativeEncryptedDialogExchange(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	password := "test"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		accountOK bool
		password  string
		replay    bool
		want      string
		paper     bool
	}{
		{"valid", true, password, false, "", false},
		{"wrong-password", true, "wrong", false, "password rejected", false},
		{"wrong-action", true, password, true, "password rejected", false},
		{"cancelled", true, "", false, "", false},
		{"unverified", false, password, false, "", false},
		{"remembered", true, "", false, "", false},
		{"remembered-paper", true, "", false, "", true},
		{"fixture-paper", true, password, false, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var next handoff
			backendCalled := false
			if tc.paper {
				if os.Getenv("PHASE4_PAPER_ADDRESS") == "" {
					t.Skip("requires the disposable Paper fixture")
				}
				next = nativePaperHandoff(os.Getenv("PHASE4_PAPER_ADDRESS"))
			} else {
				next = func(net.Conn, *bufio.Reader, io.Writer, string, [16]byte, raw, nativeSkin) error {
					backendCalled = true
					return nil
				}
			}
			remembered, err := openRemembered(filepath.Join(t.TempDir(), "authorization.db"), hash, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			defer remembered.db.Close()
			timestamp := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
			skipDialog := strings.HasPrefix(tc.name, "remembered")
			if skipDialog || !tc.accountOK {
				if err := remembered.grant([16]byte{1}, "OldName", timestamp); err != nil {
					t.Fatal(err)
				}
			}
			c, s := net.Pipe()
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(12 * time.Second))
			secret := []byte("abcdefghijklmnop")
			done := make(chan error, 1)
			go func() {
				defer s.Close()
				done <- nativeLogin(context.Background(), s, bufio.NewReader(s), externalProtocol, key, hash, func(_ context.Context, name, hash string) (verifiedProfile, error) {
					pub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
					if name != "Phase0Player" || hash != serverHash(secret, pub) || !tc.accountOK {
						return verifiedProfile{}, loginFailure
					}
					return verifiedProfile{id: [16]byte{1}, name: name, skin: nativeSkin{"fixture-texture", "fixture-signature"}}, nil
				}, next, make(chan struct{}, 1), func() bool { return true }, remembered)
			}()
			write := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			write(send(c, packetid.ServerboundLoginHello, pk.String("Phase0Player"), raw(make([]byte, 16))))
			r := bufio.NewReader(c)
			id, p, err := readPacket(r, 1024)
			if err != nil || id != int(packetid.ClientboundLoginHello) {
				t.Fatalf("expected encryption request, got %d, %v", id, err)
			}
			_, err = field(p, 0)
			write(err)
			pub, err := field(p, 512)
			write(err)
			token, err := field(p, 32)
			write(err)
			flag, err := p.ReadByte()
			if err != nil || flag != 1 || p.Len() != 0 {
				t.Fatal("expected online verification flag")
			}
			parsed, err := x509.ParsePKIXPublicKey(pub)
			write(err)
			enc := func(v []byte) pk.ByteArray {
				out, err := rsa.EncryptPKCS1v15(rand.Reader, parsed.(*rsa.PublicKey), v)
				write(err)
				return out
			}
			write(send(c, packetid.ServerboundLoginKey, enc(secret), enc(token)))
			block, err := aes.NewCipher(secret)
			write(err)
			in := bufio.NewReader(cipher.StreamReader{S: CFB8.NewCFB8Decrypt(block, secret), R: r})
			out := &cipher.StreamWriter{S: CFB8.NewCFB8Encrypt(block, secret), W: c}
			id, p, err = readPacket(in, 1024)
			if !tc.accountOK {
				if !errors.Is(err, io.EOF) || !errors.Is(<-done, loginFailure) || backendCalled {
					t.Fatal("unverified account was not disconnected")
				}
				return
			}
			if err != nil || id != int(packetid.ClientboundLoginLoginFinished) {
				t.Fatalf("expected encrypted login finish: %v", err)
			}
			uuid := make([]byte, 16)
			_, err = p.Read(uuid)
			write(err)
			wantUUID := [16]byte{1}
			if next != nil {
				wantUUID = offlineUUID("Phase0Player")
			}
			if [16]byte(uuid) != wantUUID {
				t.Fatal("unexpected frontend profile UUID")
			}
			write(send(out, packetid.ServerboundLoginLoginAcknowledged))
			id, p, err = readPacket(in, 2048)
			if skipDialog {
				if tc.paper {
					if err != nil || id != int(packetid.ClientboundConfigurationClearDialog) {
						t.Fatalf("expected remembered Paper handoff: %d, %v", id, err)
					}
					waitForPaperPlay(t, in, out, true)
					c.Close()
					<-done
				} else if !errors.Is(err, io.EOF) || <-done != nil || !backendCalled {
					t.Fatal("remembered account did not skip dialog")
				}
				entries, err := remembered.list()
				if err != nil || len(entries) != 1 || !entries[0].At.Equal(timestamp) || entries[0].Username != "Phase0Player" {
					t.Fatal("remembered login changed timestamp")
				}
				return
			}
			if err != nil || id != int(packetid.ClientboundConfigurationShowDialog) {
				t.Fatalf("expected encrypted dialog: %v", err)
			}
			if tc.name == "cancelled" {
				_ = c.Close()
				if !errors.Is(<-done, io.EOF) || backendCalled {
					t.Fatal("disconnecting at the dialog did not abort before backend handoff")
				}
				return
			}
			body, err := io.ReadAll(p)
			write(err)
			_, action, ok := strings.Cut(string(body), "percycraft:login/")
			if !ok || len(action) < 32 {
				t.Fatal("missing action nonce")
			}
			action = "percycraft:login/" + action[:32]
			if tc.replay {
				action = "percycraft:login/previous"
			}
			payload := append([]byte{10, 8, 0, 8}, "password"...)
			payload = binary.BigEndian.AppendUint16(payload, uint16(len(tc.password)))
			payload = append(payload, tc.password...)
			payload = append(payload, 0)
			write(send(out, packetid.ServerboundConfigurationCustomClickAction, pk.String(action), pk.ByteArray(payload)))
			id, p, err = readPacket(in, 1024)
			if tc.paper {
				if err != nil || id != int(packetid.ClientboundConfigurationClearDialog) {
					t.Fatalf("expected clear dialog, got %d, %v", id, err)
				}
				waitForPaperPlay(t, in, out, true)
				_ = c.Close()
				<-done
				return
			}
			if tc.name == "valid" {
				if !errors.Is(err, io.EOF) || <-done != nil || !backendCalled || !remembered.allows([16]byte{1}, time.Now()) {
					t.Fatal("valid password did not reach handoff and persist authorization")
				}
				return
			}
			if err != nil || id != int(packetid.ClientboundConfigurationDisconnect) {
				t.Fatalf("expected encrypted result: %v", err)
			}
			body, err = io.ReadAll(p)
			write(err)
			if !strings.Contains(string(body), tc.want) {
				t.Fatal("unexpected password result")
			}
			write(<-done)
			if backendCalled {
				t.Fatal("backend called without authorization")
			}
		})
	}
}

func FuzzNativeDialogResponse(f *testing.F) {
	const action = "a:b"
	f.Add([]byte{3, 'a', ':', 'b', 16, 10, 8, 0, 8, 'p', 'a', 's', 's', 'w', 'o', 'r', 'd', 0, 1, 'x', 0})
	f.Add([]byte{3, 'a', ':', 'b', 0xff, 0xff, 0xff, 0xff, 7})
	f.Fuzz(func(t *testing.T, wire []byte) {
		r := bytes.NewReader(wire)
		password, err := passwordResponse(r, action)
		if err == nil && (len(password) < 1 || len(password) > 72 || r.Len() != 0) {
			t.Fatal("accepted a response outside the probe bounds")
		}
	})
}

func FuzzNativeFrame(f *testing.F) {
	for _, seed := range [][]byte{{1, 0}, {0x80, 0x80, 0x80, 0x80, 8}, {0xff, 7}, {0}, {3, 0, 2, 1}} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, wire []byte) {
		_, p, err := readPacket(bufio.NewReader(strings.NewReader(string(wire))), 1024)
		if err == nil && (p == nil || p.Len() > 1023) {
			t.Fatal("frame length exceeded bound")
		}
	})
}

func waitForPaperPlay(t *testing.T, r *bufio.Reader, out io.Writer, wantSkin bool) {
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
			sawSkin := false
			for j := 0; j < 256; j++ {
				id, payload, err := readPacket(r, 2<<20)
				if err != nil {
					t.Fatalf("read play data: %v", err)
				}
				if id == int(packetid.ClientboundPlayPlayerInfoUpdate) {
					data, _ := io.ReadAll(payload)
					sawSkin = sawSkin || bytes.Contains(data, []byte("fixture-signature"))
				}
				if id == int(packetid.ClientboundPlayLevelChunkWithLight) {
					if wantSkin && !sawSkin {
						t.Fatal("own profile update had no skin property")
					}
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
