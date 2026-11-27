package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRememberedExpiryAndRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	now := time.Now().UTC()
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
			if err := a.grant(id, now); err != nil {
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

func TestRememberedPaginationAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.db")
	now := time.Now().UTC()
	a, err := openRemembered(path, nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := byte(1); i <= 25; i++ {
		wg.Go(func() {
			if err := a.grant([16]byte{i}, now); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	first, more, err := a.list("")
	if err != nil || !more || len(first) != 20 {
		t.Fatalf("first page: %d, %v, %v", len(first), more, err)
	}
	last, more, err := a.list(first[19].ID)
	if err != nil || more || len(last) != 5 {
		t.Fatalf("last page: %d, %v, %v", len(last), more, err)
	}
	if err := a.revoke(first[0].ID); err != nil {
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
