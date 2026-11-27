package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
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
