package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRememberedExpiryAndRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.json")
	now := time.Now().UTC()
	id := [16]byte{1}
	period, err := authPeriod("30d")
	if err != nil || period != 30*24*time.Hour {
		t.Fatalf("period: %v %v", period, err)
	}
	a, err := openRemembered(path, []byte("first"), period, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.grant(id, now); err != nil {
		t.Fatal(err)
	}
	a, err = openRemembered(path, []byte("first"), period, now)
	if err != nil {
		t.Fatal(err)
	}
	if !a.allows(id, now.Add(period-time.Nanosecond)) || a.allows(id, now.Add(period)) || a.allows(id, now.Add(-time.Second)) || a.allows([16]byte{2}, now) {
		t.Fatal("incorrect grant boundary or identity")
	}
	for _, hash := range []string{"second", "first"} {
		a, err = openRemembered(path, []byte(hash), -1, now)
		if err != nil || a.allows(id, now) {
			t.Fatalf("rotation restored old authorization: %v", err)
		}
	}
}

func TestRememberedCorruptionAndConcurrentGrants(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authorization.json")
	now := time.Now().UTC()
	a, err := openRemembered(path, nil, -1, now)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := byte(1); i <= 8; i++ {
		wg.Go(func() {
			if err := a.grant([16]byte{i}, now); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	a, err = openRemembered(path, nil, -1, now)
	if err != nil {
		t.Fatal(err)
	}
	for i := byte(1); i <= 8; i++ {
		if !a.allows([16]byte{i}, now.Add(24*time.Hour)) {
			t.Fatalf("lost record %d", i)
		}
	}
	if err := a.revoke("01000000000000000000000000000000"); err != nil {
		t.Fatal(err)
	}
	if a.allows([16]byte{1}, now) || !a.allows([16]byte{2}, now) {
		t.Fatal("single revocation affected the wrong records")
	}
	if err := a.revoke(""); err != nil {
		t.Fatal(err)
	}
	a, err = openRemembered(path, nil, -1, now)
	if err != nil {
		t.Fatal(err)
	}
	if a.allows([16]byte{2}, now) {
		t.Fatal("bulk revocation did not persist")
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"accounts":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := openRemembered(path, nil, -1, now); err == nil {
		t.Fatal("corrupt database accepted")
	}
}
