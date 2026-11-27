package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxRemembered = 2048
const maxRememberedBytes = 256 << 10

var rememberedID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type rememberedFile struct {
	Version    int                  `json:"version"`
	Generation string               `json:"password_generation"`
	Accounts   map[string]time.Time `json:"accounts"`
}

type rememberedAuth struct {
	mu     sync.Mutex
	path   string
	period time.Duration // negative means never expire
	data   rememberedFile
}

func authPeriod(value string) (time.Duration, error) {
	switch value {
	case "", "0":
		return 0, nil
	case "never":
		return -1, nil
	}
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.ParseUint(days, 10, 32)
		if err == nil && n > 0 && n <= 106751 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	}
	if d, err := time.ParseDuration(value); err == nil && d > 0 {
		return d, nil
	}
	return 0, errors.New("AUTH_REFRESH_PERIOD must be 0, never, or a positive duration such as 30d")
}

func openRemembered(path string, hash []byte, period time.Duration, now time.Time) (*rememberedAuth, error) {
	sum := sha256.Sum256(hash)
	a := &rememberedAuth{path: path, period: period, data: rememberedFile{1, hex.EncodeToString(sum[:]), make(map[string]time.Time)}}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxRememberedBytes || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, errors.New("invalid authorization file type, permissions, or size")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRememberedBytes+1))
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	var saved rememberedFile
	if len(b) > maxRememberedBytes || json.Unmarshal(b, &saved) != nil || saved.Version != 1 || len(saved.Generation) != 64 || saved.Accounts == nil || len(saved.Accounts) > maxRemembered {
		return nil, errors.New("invalid authorization file")
	}
	if _, err := hex.DecodeString(saved.Generation); err != nil {
		return nil, errors.New("invalid password generation")
	}
	if saved.Generation != a.data.Generation {
		// Persist invalidation so rotating back to an old hash cannot resurrect grants.
		if err := a.save(a.data.Accounts); err != nil {
			return nil, err
		}
		return a, nil
	}
	for id, t := range saved.Accounts {
		if !rememberedID.MatchString(id) || id == strings.Repeat("0", 32) || t.IsZero() || t.After(now) {
			return nil, errors.New("invalid authorization record")
		}
		saved.Accounts[id] = t.UTC()
	}
	a.data = saved
	return a, nil
}

func (a *rememberedAuth) allows(id [16]byte, now time.Time) bool {
	if a == nil || a.period == 0 || id == [16]byte{} {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	at, ok := a.data.Accounts[hex.EncodeToString(id[:])]
	return ok && !at.After(now) && (a.period < 0 || now.Sub(at) < a.period)
}

func (a *rememberedAuth) grant(id [16]byte, now time.Time) error {
	if a == nil || a.period == 0 {
		return nil
	}
	if id == [16]byte{} {
		return errors.New("missing verified identity")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	next := make(map[string]time.Time, len(a.data.Accounts)+1)
	for key, t := range a.data.Accounts {
		if !t.After(now) && (a.period < 0 || now.Sub(t) < a.period) {
			next[key] = t
		}
	}
	next[hex.EncodeToString(id[:])] = now.UTC()
	if len(next) > maxRemembered {
		return errors.New("authorization capacity reached")
	}
	return a.save(next)
}

// An empty ID revokes every record. Callers must authorize the administrator first.
func (a *rememberedAuth) revoke(id string) error {
	if id != "" && !rememberedID.MatchString(id) {
		return errors.New("invalid account ID")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	next := make(map[string]time.Time)
	if id != "" {
		for key, t := range a.data.Accounts {
			if key != id {
				next[key] = t
			}
		}
	}
	return a.save(next)
}

func (a *rememberedAuth) save(next map[string]time.Time) error {
	data := a.data
	data.Accounts = next
	dir := filepath.Dir(a.path)
	f, err := os.CreateTemp(dir, ".remembered-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), a.path); err != nil {
		return err
	}
	a.data = data
	if runtime.GOOS != "windows" {
		d, err := os.Open(dir)
		if err != nil {
			a.data.Accounts = make(map[string]time.Time)
			return err
		}
		defer d.Close()
		if err := d.Sync(); err != nil {
			a.data.Accounts = make(map[string]time.Time)
			return err
		}
	}
	return nil
}
