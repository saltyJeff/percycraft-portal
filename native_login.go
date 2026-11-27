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
	"fmt"
	"io"
	"log/slog"

	"math/big"
	"net"
	"net/http"
	"net/url"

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

var validName = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)
var loginFailure = errors.New("login not verified")

type nativeSkin struct{ Value, Signature string }
type verifiedProfile struct {
	id   [16]byte
	name string
	skin nativeSkin
}
type verifier func(context.Context, string, string) (verifiedProfile, error)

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

func verifyAccount(ctx context.Context, name, hash string) (verifiedProfile, error) {
	q := url.Values{"username": {name}, "serverId": {hash}}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://sessionserver.mojang.com/session/minecraft/hasJoined?"+q.Encode(), nil)
	if err != nil {
		return verifiedProfile{}, loginFailure
	}
	resp, err := accountHTTP.Do(req)
	if err != nil {
		return verifiedProfile{}, loginFailure
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return verifiedProfile{}, loginFailure
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10+1))
	if err != nil || len(body) > 16<<10 {
		return verifiedProfile{}, loginFailure
	}
	var profile struct {
		Name, ID   string
		Properties []struct{ Name, Value, Signature string }
	}
	if json.Unmarshal(body, &profile) != nil || !strings.EqualFold(profile.Name, name) || len(profile.ID) != 32 {
		return verifiedProfile{}, loginFailure
	}
	account := verifiedProfile{name: profile.Name}
	if _, err := hex.Decode(account.id[:], []byte(profile.ID)); err != nil || account.id == [16]byte{} {
		return verifiedProfile{}, loginFailure
	}
	for _, prop := range profile.Properties {
		if prop.Name == "textures" && len(prop.Value) > 0 && len(prop.Value) <= 8192 && len(prop.Signature) > 0 && len(prop.Signature) <= 1024 {
			account.skin = nativeSkin{prop.Value, prop.Signature}
			break
		}
	}
	return account, nil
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
		"type": "notice", "title": "Percycraft login", "pause": byte(0), "after_action": "wait_for_response",
		"inputs": []map[string]any{{"type": "minecraft:text", "key": "password", "label": "Player password", "max_length": int32(72)}},
		"action": map[string]any{"label": "Submit", "action": map[string]any{"type": "minecraft:dynamic/custom", "id": action}},
	})
}

type handoff func(net.Conn, *bufio.Reader, io.Writer, string, [16]byte, raw, nativeSkin) error

func nativeDisconnect(c net.Conn, out io.Writer, message string) error {
	if err := c.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	reason, err := nbtBytes(map[string]string{"text": message})
	if err != nil {
		return err
	}
	return send(out, packetid.ClientboundConfigurationDisconnect, reason)
}

func offlineUUID(name string) [16]byte {
	id := md5.Sum([]byte("OfflinePlayer:" + name))
	id[6] = id[6]&15 | 48 // version 3
	id[8] = id[8]&63 | 128
	return id
}

func nativeLogin(ctx context.Context, c net.Conn, r *bufio.Reader, protocol int32, key *rsa.PrivateKey, hash []byte, verify verifier, next handoff, loginSlot chan struct{}, allowPassword func() bool, remembered *rememberedAuth) error {
	if protocol != version.ProtocolVersion {
		reason := fmt.Sprintf(`{"text":"Unsupported Minecraft protocol: client %d, server %d."}`, protocol, version.ProtocolVersion)
		return send(c, packetid.ClientboundLoginLoginDisconnect, pk.String(reason))
	}
	release := func() {}
	if loginSlot != nil {
		select {
		case loginSlot <- struct{}{}:
			release = func() { <-loginSlot; release = func() {} }
			defer func() { release() }()
		default:
			return errors.New("native login busy")
		}
	}
	_ = c.SetDeadline(time.Now().Add(12 * time.Second))
	id, payload, err := readPacket(r, 128)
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
	verifyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	account, err := verify(verifyCtx, string(name), serverHash(secret[:], pub))
	cancel()
	clear(secret[:])
	if err != nil || account.id == [16]byte{} {
		return loginFailure
	}
	// Auth is keyed by the verified account, but a Paper-backed client needs the
	// offline identity Paper will present in play. Never use it for verification.
	frontendID := account.id
	if next != nil {
		frontendID = offlineUUID(string(name))
	}
	if err := send(out, packetid.ClientboundLoginLoginFinished, raw(frontendID[:]), pk.String(name), account.skin.properties(), raw(sessionID[:])); err != nil {
		return err
	}
	id, payload, err = readPacket(in, 128)
	if err != nil || id != int(packetid.ServerboundLoginLoginAcknowledged) || payload.Len() != 0 {
		return badPacket
	}
	if entry, ok := remembered.lookup(account.id, time.Now()); next != nil && ok {
		if entry.Username != account.name {
			if err := remembered.noteUsername(account.id, account.name, entry.ID); err != nil {
				slog.Warn("Could not update remembered username", "error", err)
			}
		}
		release()
		return next(c, in, out, string(name), frontendID, nil, account.skin)
	}
	_ = c.SetDeadline(time.Now().Add(60 * time.Second))
	action := "percycraft:login/" + hex.EncodeToString(actionNonce[:])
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
			accepted := err == nil && allowPassword() && bcrypt.CompareHashAndPassword(hash, submitted) == nil
			clear(submitted)
			if accepted && next != nil {
				// A persistence failure grants no remembered access. The verified
				// password still authorizes this connection.
				if err := remembered.grant(account.id, account.name, time.Now()); err != nil {
					slog.Warn("Could not remember native authorization", "error", err)
				}
				release()
				return next(c, in, out, string(name), frontendID, settings, account.skin)
			}
			return nativeDisconnect(c, out, "Percycraft: password rejected or login busy.")
		default:
			return badPacket
		}
	}
	return badPacket
}
