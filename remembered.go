package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

const maxRemembered = 2048
const maxRememberedBytes = 8 << 20

var authMeta = []byte("metadata-v1")
var authAccounts = []byte("accounts-v1")
var authGeneration = []byte("password-generation")
var authCount = []byte("count")
var errAuthCapacity = errors.New("remembered authorization capacity reached")

type rememberedAuth struct {
	db     *bolt.DB
	period time.Duration
}
type rememberedEntry struct {
	ID string
	At time.Time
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

func openRemembered(path string, hash []byte, period time.Duration) (*rememberedAuth, error) {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Size() > maxRememberedBytes || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, errors.New("invalid authorization database type, permissions, or size")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(hash)
	err = db.Update(func(tx *bolt.Tx) error {
		meta := tx.Bucket(authMeta)
		accounts := tx.Bucket(authAccounts)
		if meta == nil && accounts == nil && emptyAuthDB(tx) {
			var err error
			if meta, err = tx.CreateBucket(authMeta); err != nil {
				return err
			}
			if _, err = tx.CreateBucket(authAccounts); err != nil {
				return err
			}
			if err = putCount(meta, 0); err != nil {
				return err
			}
			return meta.Put(authGeneration, sum[:])
		}
		if meta == nil || accounts == nil || len(meta.Get(authGeneration)) != 32 || countOf(meta) < 0 {
			return errors.New("invalid authorization database schema")
		}
		if !bytes.Equal(meta.Get(authGeneration), sum[:]) {
			if err := resetAuthAccounts(tx); err != nil {
				return err
			}
			return meta.Put(authGeneration, sum[:])
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &rememberedAuth{db, period}, nil
}

func emptyAuthDB(tx *bolt.Tx) bool { k, _ := tx.Cursor().First(); return k == nil }

func countOf(meta *bolt.Bucket) int {
	b := meta.Get(authCount)
	if len(b) != 4 {
		return -1
	}
	n := binary.BigEndian.Uint32(b)
	if n > maxRemembered {
		return -1
	}
	return int(n)
}
func putCount(meta *bolt.Bucket, n int) error {
	return meta.Put(authCount, binary.BigEndian.AppendUint32(nil, uint32(n)))
}
func resetAuthAccounts(tx *bolt.Tx) error {
	if err := tx.DeleteBucket(authAccounts); err != nil {
		return err
	}
	if _, err := tx.CreateBucket(authAccounts); err != nil {
		return err
	}
	return putCount(tx.Bucket(authMeta), 0)
}
func decodeAuthTime(b []byte) (time.Time, bool) {
	if len(b) != 12 {
		return time.Time{}, false
	}
	ns := binary.BigEndian.Uint32(b[8:])
	sec := binary.BigEndian.Uint64(b[:8])
	if sec == 0 || sec > 253402300799 || ns >= 1e9 {
		return time.Time{}, false
	}
	return time.Unix(int64(sec), int64(ns)).UTC(), true
}
func (a *rememberedAuth) current(b []byte, now time.Time) bool {
	at, ok := decodeAuthTime(b)
	return ok && !at.After(now) && (a.period < 0 || now.Sub(at) < a.period)
}
func (a *rememberedAuth) allows(id [16]byte, now time.Time) bool {
	if a == nil || a.period == 0 || id == [16]byte{} {
		return false
	}
	allowed := false
	err := a.db.View(func(tx *bolt.Tx) error { allowed = a.current(tx.Bucket(authAccounts).Get(id[:]), now); return nil })
	return err == nil && allowed
}
func (a *rememberedAuth) grant(id [16]byte, now time.Time) error {
	if a == nil || a.period == 0 {
		return nil
	}
	if id == [16]byte{} || now.Unix() <= 0 || now.Year() > 9999 {
		return errors.New("invalid verified identity or timestamp")
	}
	return a.db.Update(func(tx *bolt.Tx) error {
		users, meta := tx.Bucket(authAccounts), tx.Bucket(authMeta)
		if users.Get(id[:]) == nil {
			n := countOf(meta)
			if n < 0 {
				return errors.New("invalid authorization count")
			}
			if n >= maxRemembered {
				return errAuthCapacity
			}
			if err := putCount(meta, n+1); err != nil {
				return err
			}
		}
		b := binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
		b = binary.BigEndian.AppendUint32(b, uint32(now.Nanosecond()))
		return users.Put(id[:], b)
	})
}
func authID(text string) ([16]byte, error) {
	var id [16]byte
	if len(text) != 32 {
		return id, errors.New("account ID must be 32 hexadecimal digits")
	}
	_, err := hex.Decode(id[:], []byte(text))
	if err != nil || id == [16]byte{} {
		return id, errors.New("invalid account ID")
	}
	return id, nil
}
func (a *rememberedAuth) revoke(text string) error {
	if text == "" {
		return a.db.Update(resetAuthAccounts)
	}
	id, err := authID(text)
	if err != nil {
		return err
	}
	return a.db.Update(func(tx *bolt.Tx) error {
		users, meta := tx.Bucket(authAccounts), tx.Bucket(authMeta)
		if users.Get(id[:]) == nil {
			return nil
		}
		n := countOf(meta)
		if n <= 0 {
			return errors.New("invalid authorization count")
		}
		if err := users.Delete(id[:]); err != nil {
			return err
		}
		return putCount(meta, n-1)
	})
}
func (a *rememberedAuth) list(after string) (entries []rememberedEntry, more bool, err error) {
	var id [16]byte
	if after != "" {
		id, err = authID(after)
		if err != nil {
			return nil, false, err
		}
	}
	err = a.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(authAccounts).Cursor()
		k, v := c.First()
		if after != "" {
			k, v = c.Seek(id[:])
			if bytes.Equal(k, id[:]) {
				k, v = c.Next()
			}
		}
		for ; k != nil; k, v = c.Next() {
			if len(entries) == 20 {
				more = true
				break
			}
			at, ok := decodeAuthTime(v)
			if !ok || len(k) != 16 {
				return errors.New("invalid authorization record")
			}
			entries = append(entries, rememberedEntry{hex.EncodeToString(k), at})
		}
		return nil
	})
	return
}
