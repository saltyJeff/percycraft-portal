package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"runtime"
	"sort"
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
var authRecordVersion = []byte("record-version")
var errAuthCapacity = errors.New("remembered authorization capacity reached")

type rememberedAuth struct {
	db     *bolt.DB
	period time.Duration
}
type rememberedEntry struct {
	ID             uint64
	Username, UUID string
	At             time.Time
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
	if d, err := time.ParseDuration(value); err == nil && d >= time.Second {
		return d, nil
	}
	return 0, errors.New("AUTH_REFRESH_PERIOD must be 0, never, or a duration of at least one second such as 30d")
}

func openRemembered(path string, hash []byte, period time.Duration) (auth *rememberedAuth, err error) {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Size() > maxRememberedBytes || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, errors.New("invalid authorization database type, permissions, or size")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var db *bolt.DB
	defer func() {
		if recover() != nil {
			if db != nil {
				_ = db.Close()
			}
			auth, err = nil, errors.New("corrupt authorization database")
		}
	}()
	db, err = bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(hash)
	err = db.Update(func(tx *bolt.Tx) error {
		meta, accounts := tx.Bucket(authMeta), tx.Bucket(authAccounts)
		first, _ := tx.Cursor().First()
		if meta == nil && accounts == nil && first == nil {
			var err error
			if meta, err = tx.CreateBucket(authMeta); err != nil {
				return err
			}
			if accounts, err = tx.CreateBucket(authAccounts); err != nil {
				return err
			}
			if err = putCount(meta, 0); err != nil {
				return err
			}
			if err = meta.Put(authGeneration, sum[:]); err != nil {
				return err
			}
		}
		if meta == nil || accounts == nil || len(meta.Get(authGeneration)) != 32 || countOf(meta) < 0 {
			return errors.New("invalid authorization database schema")
		}
		version := meta.Get(authRecordVersion)
		if version != nil && !bytes.Equal(version, []byte{2}) {
			return errors.New("unsupported authorization record version")
		}
		if !bytes.Equal(meta.Get(authGeneration), sum[:]) {
			if err := resetAuthAccounts(tx); err != nil {
				return err
			}
			if err := meta.Put(authGeneration, sum[:]); err != nil {
				return err
			}
		} else if version == nil {
			if err := migrateAuthRecords(meta, accounts); err != nil {
				return err
			}
		}
		return meta.Put(authRecordVersion, []byte{2})
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &rememberedAuth{db, period}, nil
}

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
	if len(b) != 8 {
		return time.Time{}, false
	}
	sec := binary.BigEndian.Uint64(b)
	if sec == 0 || sec > 253402300799 {
		return time.Time{}, false
	}
	return time.Unix(int64(sec), 0).UTC(), true
}
func decodeAuthRecord(b []byte) (rememberedEntry, bool) {
	if len(b) < 16 || len(b) > 32 {
		return rememberedEntry{}, false
	}
	at, ok := decodeAuthTime(b[:8])
	id := binary.BigEndian.Uint64(b[8:16])
	name := string(b[16:])
	return rememberedEntry{ID: id, Username: name, At: at}, ok && id != 0 && (name == "" || validName.MatchString(name))
}
func migrateAuthRecords(meta, accounts *bolt.Bucket) error {
	var keys [][16]byte
	if err := accounts.ForEach(func(k, v []byte) error {
		if len(k) != 16 || len(keys) >= maxRemembered {
			return errors.New("invalid legacy authorization key")
		}
		if len(v) != 12 || binary.BigEndian.Uint32(v[8:]) >= 1e9 {
			return errors.New("invalid legacy authorization timestamp")
		}
		if _, ok := decodeAuthTime(v[:8]); !ok {
			return errors.New("invalid legacy authorization timestamp")
		}
		keys = append(keys, [16]byte(k))
		return nil
	}); err != nil {
		return err
	}
	if len(keys) != countOf(meta) {
		return errors.New("invalid legacy authorization count")
	}
	for _, k := range keys {
		id, err := nextAuthID(meta)
		if err != nil {
			return err
		}
		if err = accounts.Put(k[:], binary.BigEndian.AppendUint64(bytes.Clone(accounts.Get(k[:])[:8]), id)); err != nil {
			return err
		}
	}
	return nil
}
func nextAuthID(meta *bolt.Bucket) (uint64, error) {
	id, err := meta.NextSequence()
	if err == nil && id == 0 {
		err = errors.New("authorization ID exhausted")
	}
	return id, err
}
func (a *rememberedAuth) lookup(id [16]byte, now time.Time) (rememberedEntry, bool) {
	if a == nil || a.period == 0 || id == [16]byte{} {
		return rememberedEntry{}, false
	}
	var entry rememberedEntry
	var ok bool
	err := a.db.View(func(tx *bolt.Tx) error { entry, ok = decodeAuthRecord(tx.Bucket(authAccounts).Get(id[:])); return nil })
	return entry, err == nil && ok && !entry.At.After(now) && (a.period < 0 || now.Sub(entry.At) < a.period)
}
func (a *rememberedAuth) allows(id [16]byte, now time.Time) bool {
	_, ok := a.lookup(id, now)
	return ok
}
func (a *rememberedAuth) noteUsername(id [16]byte, name string, expected uint64) error {
	if !validName.MatchString(name) {
		return errors.New("invalid verified username")
	}
	return a.db.Update(func(tx *bolt.Tx) error {
		users := tx.Bucket(authAccounts)
		b := users.Get(id[:])
		entry, ok := decodeAuthRecord(b)
		if !ok || entry.ID != expected || entry.Username == name {
			return nil
		}
		return users.Put(id[:], append(bytes.Clone(b[:16]), name...))
	})
}
func (a *rememberedAuth) grant(id [16]byte, username string, now time.Time) error {
	if a == nil || a.period == 0 {
		return nil
	}
	if id == [16]byte{} || !validName.MatchString(username) || now.Unix() <= 0 || now.Year() > 9999 {
		return errors.New("invalid verified identity or timestamp")
	}
	return a.db.Update(func(tx *bolt.Tx) error {
		users, meta := tx.Bucket(authAccounts), tx.Bucket(authMeta)
		var number uint64
		if previous := users.Get(id[:]); previous == nil {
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
			var err error
			number, err = nextAuthID(meta)
			if err != nil {
				return err
			}
		} else {
			entry, ok := decodeAuthRecord(previous)
			if !ok {
				return errors.New("invalid authorization record")
			}
			number = entry.ID
		}
		b := binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
		b = binary.BigEndian.AppendUint64(b, number)
		return users.Put(id[:], append(b, username...))
	})
}

var errAuthSelector = errors.New("provide a numeric account ID or UUID")

func (a *rememberedAuth) revoke(text string) error {
	if text == "" {
		return a.db.Update(resetAuthAccounts)
	}
	var uuid []byte
	var id uint64
	var err error
	if len(text) == 32 {
		uuid, err = hex.DecodeString(text)
	} else {
		id, err = strconv.ParseUint(text, 10, 64)
	}
	if err != nil || (uuid == nil && id == 0) {
		return errAuthSelector
	}
	return a.db.Update(func(tx *bolt.Tx) error {
		users, meta := tx.Bucket(authAccounts), tx.Bucket(authMeta)
		key := uuid
		if key == nil {
			c := users.Cursor()
			for k, v := c.First(); k != nil; k, v = c.Next() {
				if entry, ok := decodeAuthRecord(v); ok && entry.ID == id {
					key = bytes.Clone(k)
					break
				}
			}
		}
		if key == nil || users.Get(key) == nil {
			return nil
		}
		n := countOf(meta)
		if n <= 0 {
			return errors.New("invalid authorization count")
		}
		if err := users.Delete(key); err != nil {
			return err
		}
		return putCount(meta, n-1)
	})
}
func (a *rememberedAuth) list() (entries []rememberedEntry, err error) {
	err = a.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(authAccounts).ForEach(func(k, v []byte) error {
			entry, ok := decodeAuthRecord(v)
			if !ok || len(k) != 16 || len(entries) >= maxRemembered {
				return errors.New("invalid authorization record")
			}
			entry.UUID = hex.EncodeToString(k)
			entries = append(entries, entry)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return entries, nil
}
