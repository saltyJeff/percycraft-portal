// native is a loopback-only configuration dialog probe for the disposable fixture.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5" // Required for Paper's offline UUID format, not for authentication.
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/mj41/go-mc26/data/packetid"
	"github.com/mj41/go-mc26/data/version"
	"github.com/mj41/go-mc26/nbt"
	"github.com/mj41/go-mc26/net/CFB8"
	pk "github.com/mj41/go-mc26/net/packet"
	"golang.org/x/crypto/bcrypt"
)

const listenAddr = "127.0.0.1:25570"

var validName = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)
var loginFailure = errors.New("login not verified")

type verifier func(context.Context, string, string) ([16]byte, error)

// Java's signed BigInteger rendering, required by the Minecraft session protocol.
func serverHash(secret, public []byte) string {
	h := sha1.New()
	_, _ = h.Write(secret)
	_, _ = h.Write(public)
	b := h.Sum(nil)
	n := new(big.Int).SetBytes(b)
	if b[0]&128 != 0 {
		n.Sub(n, new(big.Int).Lsh(big.NewInt(1), 160))
	}
	return n.Text(16)
}

var accountHTTP = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func verifyAccount(ctx context.Context, name, hash string) ([16]byte, error) {
	var uuid [16]byte
	q := url.Values{"username": {name}, "serverId": {hash}}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://sessionserver.mojang.com/session/minecraft/hasJoined?"+q.Encode(), nil)
	if err != nil {
		return uuid, loginFailure
	}
	resp, err := accountHTTP.Do(req)
	if err != nil {
		return uuid, loginFailure
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return uuid, loginFailure
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10+1))
	if err != nil || len(body) > 16<<10 {
		return uuid, loginFailure
	}
	var profile struct{ Name, ID string }
	if json.Unmarshal(body, &profile) != nil || !strings.EqualFold(profile.Name, name) || len(profile.ID) != 32 {
		return uuid, loginFailure
	}
	if _, err := hex.Decode(uuid[:], []byte(profile.ID)); err != nil || uuid == [16]byte{} {
		return [16]byte{}, loginFailure
	}
	return uuid, nil
}

func nbtBytes(value any) (raw, error) {
	var b bytes.Buffer
	e := nbt.NewEncoder(&b)
	e.NetworkFormat(true)
	err := e.Encode(value, "")
	return b.Bytes(), err
}

func dialog(action string) (raw, error) {
	// Configuration uses the context-free NBT codec, not a registry-holder ID.
	return nbtBytes(map[string]any{
		"type": "notice", "title": "Percycraft Phase 0", "pause": byte(0), "after_action": "wait_for_response",
		"inputs": []map[string]any{{"type": "minecraft:text", "key": "password", "label": "Disposable player password (visible)", "max_length": int32(72)}},
		"action": map[string]any{"label": "Submit", "action": map[string]any{"type": "minecraft:dynamic/custom", "id": action}},
	})
}

type handoff func(net.Conn, *bufio.Reader, io.Writer, string, [16]byte, raw) error

func offlineUUID(name string) [16]byte {
	id := md5.Sum([]byte("OfflinePlayer:" + name))
	id[6] = id[6]&15 | 48 // version 3
	id[8] = id[8]&63 | 128
	return id
}

func probe(c net.Conn, key *rsa.PrivateKey, hash []byte, verify verifier, next handoff, loginSlot chan struct{}) error {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReaderSize(c, 1024)
	id, payload, err := readPacket(r, 1024)
	if err != nil || id != 0 {
		return badPacket
	}
	protocol, err := signedVarint(payload)
	if err != nil {
		return badPacket
	}
	if _, err := field(payload, 255); err != nil {
		return err
	}
	if _, err := payload.Seek(2, io.SeekCurrent); err != nil {
		return err
	}
	state, err := varint(payload)
	if err != nil || payload.Len() != 0 {
		return badPacket
	}
	if state == 1 {
		return serveStatus(c, r)
	}
	if state != 2 || protocol != version.ProtocolVersion {
		return badPacket
	}
	if loginSlot != nil {
		select {
		case loginSlot <- struct{}{}:
			defer func() { <-loginSlot }()
		default:
			return errors.New("probe already handling a login or gameplay session")
		}
	}
	_ = c.SetDeadline(time.Now().Add(12 * time.Second))
	id, payload, err = readPacket(r, 128)
	if err != nil || id != int(packetid.ServerboundLoginHello) {
		return badPacket
	}
	name, err := field(payload, 16)
	if err != nil || !validName.Match(name) || payload.Len() != 16 {
		return badPacket
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return loginFailure
	}
	var challenge, actionNonce, sessionID [16]byte
	for _, dst := range [][]byte{challenge[:], actionNonce[:], sessionID[:]} {
		if _, err := rand.Read(dst); err != nil {
			return loginFailure
		}
	}
	// Mark the random independent login session as a version 4 UUID.
	sessionID[6] = sessionID[6]&15 | 64
	sessionID[8] = sessionID[8]&63 | 128
	if err := send(c, packetid.ClientboundLoginHello, pk.String(""), pk.ByteArray(pub), pk.ByteArray(challenge[:]), pk.Boolean(true)); err != nil {
		return err
	}
	id, payload, err = readPacket(r, 1024)
	if err != nil || id != int(packetid.ServerboundLoginKey) {
		return badPacket
	}
	encryptedSecret, err := field(payload, key.Size())
	if err != nil || len(encryptedSecret) != key.Size() {
		return badPacket
	}
	encryptedToken, err := field(payload, key.Size())
	if err != nil || len(encryptedToken) != key.Size() || payload.Len() != 0 {
		return badPacket
	}
	var token, secret [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return loginFailure
	}
	if _, err := rand.Read(secret[:]); err != nil {
		return loginFailure
	}
	errS := rsa.DecryptPKCS1v15SessionKey(rand.Reader, key, encryptedSecret, secret[:])
	errT := rsa.DecryptPKCS1v15SessionKey(rand.Reader, key, encryptedToken, token[:])
	if errS != nil || errT != nil || subtle.ConstantTimeCompare(token[:], challenge[:]) != 1 {
		return loginFailure
	}
	block, err := aes.NewCipher(secret[:])
	if err != nil {
		return loginFailure
	}
	in := bufio.NewReaderSize(cipher.StreamReader{S: CFB8.NewCFB8Decrypt(block, secret[:]), R: r}, 1024)
	out := &cipher.StreamWriter{S: CFB8.NewCFB8Encrypt(block, secret[:]), W: c}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	uuid, err := verify(ctx, string(name), serverHash(secret[:], pub))
	cancel()
	clear(secret[:])
	if err != nil || uuid == [16]byte{} {
		return loginFailure
	}
	// Auth is keyed by the verified account, but a Paper-backed client needs the
	// offline identity Paper will present in play. Never use it for verification.
	frontendID := uuid
	if next != nil {
		frontendID = offlineUUID(string(name))
	}
	if err := send(out, packetid.ClientboundLoginLoginFinished, raw(frontendID[:]), pk.String(name), pk.VarInt(0), raw(sessionID[:])); err != nil {
		return err
	}
	id, payload, err = readPacket(in, 128)
	if err != nil || id != int(packetid.ServerboundLoginLoginAcknowledged) || payload.Len() != 0 {
		return badPacket
	}
	_ = c.SetDeadline(time.Now().Add(60 * time.Second))
	action := "percycraft:probe/" + hex.EncodeToString(actionNonce[:])
	data, err := dialog(action)
	if err != nil {
		return err
	}
	if err := send(out, packetid.ClientboundConfigurationShowDialog, data); err != nil {
		return err
	}
	// Bound and retain Client Information for replay after Paper's login. Client
	// plugin payloads before authentication are discarded, not replayed.
	var settings raw
	for i := 0; i < 8; i++ {
		id, payload, err = readPacket(in, 2048)
		if err != nil {
			return err
		}
		switch id {
		case int(packetid.ServerboundConfigurationClientInformation):
			if settings != nil || payload.Len() > 256 {
				return badPacket
			}
			settings, err = io.ReadAll(payload)
			if err != nil {
				return err
			}
		case int(packetid.ServerboundConfigurationCustomPayload):
			continue
		case int(packetid.ServerboundConfigurationCustomClickAction):
			submitted, err := passwordResponse(payload, action)
			accepted := err == nil && bcrypt.CompareHashAndPassword(hash, submitted) == nil
			clear(submitted)
			if accepted && next != nil {
				return next(c, in, out, string(name), frontendID, settings)
			}
			msg := "Probe: password rejected. No Paper connection opened."
			if accepted {
				msg = "Probe: encrypted password accepted. No Paper connection opened."
			}
			reason, err := nbtBytes(map[string]string{"text": msg})
			if err != nil {
				return err
			}
			return send(out, packetid.ClientboundConfigurationDisconnect, reason)
		default:
			return badPacket
		}
	}
	return badPacket
}

func main() {
	if len(os.Args) != 2 && (len(os.Args) != 3 || os.Args[2] != "--fixture-backend") {
		log.Fatal("usage: native (--disposable-test-password | <bcrypt hash file>) [--fixture-backend]")
	}
	var next handoff
	if len(os.Args) == 3 {
		next = paperHandoff
	}
	var hash []byte
	if os.Args[1] == "--disposable-test-password" {
		var err error
		hash, err = bcrypt.GenerateFromPassword([]byte("test"), bcrypt.DefaultCost)
		if err != nil {
			log.Fatal("could not initialize disposable probe password")
		}
	} else {
		contents, err := os.ReadFile(os.Args[1])
		if err != nil {
			log.Fatal("could not read probe hash file")
		}
		hash = bytes.TrimSpace(contents)
		if cost, err := bcrypt.Cost(hash); err != nil || cost > 14 {
			log.Fatal("invalid or excessively expensive probe bcrypt hash")
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal("RSA initialization failed")
	}
	l, err := net.Listen("tcp4", listenAddr)
	if err != nil {
		log.Fatal(err)
	}
	defer l.Close()
	log.Printf("Phase 0 native dialog probe, protocol %d at %s; fixture backend: %t", version.ProtocolVersion, listenAddr, next != nil)
	connections := make(chan struct{}, 8)
	loginSlot := make(chan struct{}, 1)
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		select {
		case connections <- struct{}{}:
			go func() {
				defer func() { <-connections }()
				if err := probe(c, key, hash, verifyAccount, next, loginSlot); err != nil && !errors.Is(err, io.EOF) {
					log.Print("phase 0 connection ended with a protocol or transport error")
				}
			}()
		default:
			_ = c.Close()
		}
	}
}
