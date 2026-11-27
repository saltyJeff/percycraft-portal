package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"io"
	"net"
	"runtime"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func percentiles(samples []time.Duration) (median, p95, p99 time.Duration) {
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	n := len(sorted)
	if n == 0 {
		return 0, 0, 0
	}
	return sorted[n/2], sorted[(n*95)/100], sorted[(n*99)/100]
}

func startEchoBackend(tb testing.TB) string {
	tb.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return l.Addr().String()
}

func TestRepeatedConnectionCyclesNoLeak(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	backendAddr := startEchoBackend(t)
	stats := newPortalStats()
	status := &externalStatus{backend: backendAddr, stats: stats, expires: time.Now().Add(time.Hour)}
	dash := newDashboard(ctx, status, nil, nil, nil)
	status.dashboard = dash

	cfg, hostKey := testSSHServerConfig(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	serveDone := make(chan error, 1)
	go func() { serveDone <- serveSSHListener(ctx, l, cfg, backendAddr, nil, status, nil) }()
	addr := l.Addr().String()

	runCycle := func() {
		rawP, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if tc, ok := rawP.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		pc, pch, preq, err := ssh.NewClientConn(rawP, addr, &ssh.ClientConfig{
			User: "player", Auth: []ssh.AuthMethod{ssh.Password("test")}, HostKeyCallback: ssh.FixedHostKey(hostKey),
		})
		if err != nil {
			rawP.Close()
			t.Fatal(err)
		}
		player := ssh.NewClient(pc, pch, preq)
		fwd, err := player.Dial("tcp", "localhost:25565")
		if err != nil {
			player.Close()
			t.Fatal(err)
		}
		_, _ = io.WriteString(fwd, "ping")
		buf := make([]byte, 4)
		if _, err := io.ReadFull(fwd, buf); err != nil || string(buf) != "ping" {
			t.Fatalf("echo failed: %q (%v)", buf, err)
		}
		_ = fwd.Close()
		_ = player.Close()

		rawA, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if tc, ok := rawA.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		ac, ach, areq, err := ssh.NewClientConn(rawA, addr, &ssh.ClientConfig{
			User: "admin", Auth: []ssh.AuthMethod{ssh.Password("admin-test")}, HostKeyCallback: ssh.FixedHostKey(hostKey),
		})
		if err != nil {
			rawA.Close()
			t.Fatal(err)
		}
		admin := ssh.NewClient(ac, ach, areq)
		resp, _ := forwardDashboardHTTP(t, admin, "GET", "/api/status", "", dashboardHost, "")
		if resp.StatusCode != 200 {
			admin.Close()
			t.Fatalf("dashboard status: %d", resp.StatusCode)
		}
		_ = admin.Close()
	}

	for i := 0; i < 3; i++ {
		runCycle()
	}
	time.Sleep(50 * time.Millisecond)
	runtime.GC()
	baseline := runtime.NumGoroutine()

	for i := 0; i < 50; i++ {
		runCycle()
	}

	deadline := time.Now().Add(2 * time.Second)
	for (stats.activeSSH.Load() != 0 || stats.pendingDetections.Load() != 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if stats.activeSSH.Load() != 0 || stats.pendingDetections.Load() != 0 {
		t.Fatalf("counters did not return to zero: activeSSH=%d pendingDetect=%d",
			stats.activeSSH.Load(), stats.pendingDetections.Load())
	}

	settle := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > baseline+6 && time.Now().Before(settle) {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baseline+6 {
		t.Fatalf("goroutines grew across 50 cycles: baseline=%d after=%d", baseline, after)
	}

	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serveSSHListener did not exit")
	}
}

func TestLoopbackLatencyProfile(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	// Native password auth latency (20 iterations).
	nativePassSamples := make([]time.Duration, 0, 20)
	for i := 0; i < 20; i++ {
		start := time.Now()
		sawDialog, backendCalled, err := runRememberedNativeAttempt(t, key, hash, nil, [16]byte{1}, "PerfPlayer", "127.0.0.1", "test")
		if err != nil || !sawDialog || !backendCalled {
			t.Fatalf("native password attempt failed: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
		}
		nativePassSamples = append(nativePassSamples, time.Since(start))
	}
	med, p95, p99 := percentiles(nativePassSamples)
	t.Logf("Loopback native password auth (n=20): median=%s p95=%s p99=%s", med, p95, p99)

	// SSH establish + single-player forwarded echo RTT.
	backendAddr := startEchoBackend(t)
	cfg, hostKey := testSSHServerConfig(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = serveSSHListener(ctx, l, cfg, backendAddr, nil, nil, nil) }()
	addr := l.Addr().String()

	sshEstSamples := make([]time.Duration, 0, 20)
	for i := 0; i < 20; i++ {
		start := time.Now()
		client := dialRoleSSH(t, addr, hostKey, "player", "test")
		sshEstSamples = append(sshEstSamples, time.Since(start))
		_ = client.Close()
	}
	med, p95, p99 = percentiles(sshEstSamples)
	t.Logf("Loopback SSH connection establish (n=20): median=%s p95=%s p99=%s", med, p95, p99)

	client := dialRoleSSH(t, addr, hostKey, "player", "test")
	fwd, err := client.Dial("tcp", "localhost:25565")
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()
	rttSamples := make([]time.Duration, 0, 100)
	payload := []byte("0123456789abcdef0123456789abcdef")
	reply := make([]byte, len(payload))
	for i := 0; i < 100; i++ {
		start := time.Now()
		if _, err := fwd.Write(payload); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(fwd, reply); err != nil {
			t.Fatal(err)
		}
		rttSamples = append(rttSamples, time.Since(start))
	}
	med, p95, p99 = percentiles(rttSamples)
	t.Logf("Loopback SSH forwarded echo RTT (n=100, 32B): median=%s p95=%s p99=%s", med, p95, p99)
}

func BenchmarkNativeAuthentication(b *testing.B) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		b.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sawDialog, backendCalled, err := runRememberedNativeAttempt(b, key, hash, nil, [16]byte{1}, "BenchPlayer", "127.0.0.1", "test")
		if err != nil || !sawDialog || !backendCalled {
			b.Fatalf("native auth failed: dialog=%v backend=%v err=%v", sawDialog, backendCalled, err)
		}
	}
}

func BenchmarkSSHConnectionEstablish(b *testing.B) {
	cfg, hostKey := testSSHServerConfig(&testing.T{})
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = serveSSHListener(ctx, l, cfg, "127.0.0.1:1", nil, nil, nil) }()
	addr := l.Addr().String()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rawConn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			b.Fatal(err)
		}
		if tc, ok := rawConn.(*net.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		cc, ch, req, err := ssh.NewClientConn(rawConn, addr, &ssh.ClientConfig{
			User:            "player",
			Auth:            []ssh.AuthMethod{ssh.Password("test")},
			HostKeyCallback: ssh.FixedHostKey(hostKey),
		})
		if err != nil {
			rawConn.Close()
			b.Fatal(err)
		}
		_ = cc.Close()
		go ssh.DiscardRequests(req)
		for range ch {
		}
	}
}

func BenchmarkSSHForwardRTT(b *testing.B) {
	backendAddr := startEchoBackend(b)
	cfg, hostKey := testSSHServerConfig(&testing.T{})
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = serveSSHListener(ctx, l, cfg, backendAddr, nil, nil, nil) }()

	rawConn, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if err != nil {
		b.Fatal(err)
	}
	defer rawConn.Close()
	cc, ch, req, err := ssh.NewClientConn(rawConn, l.Addr().String(), &ssh.ClientConfig{
		User: "player", Auth: []ssh.AuthMethod{ssh.Password("test")}, HostKeyCallback: ssh.FixedHostKey(hostKey),
	})
	if err != nil {
		b.Fatal(err)
	}
	client := ssh.NewClient(cc, ch, req)
	defer client.Close()
	fwd, err := client.Dial("tcp", "localhost:25565")
	if err != nil {
		b.Fatal(err)
	}
	defer fwd.Close()

	payload := []byte(fmt.Sprintf("%032d", 1))
	reply := make([]byte, len(payload))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := fwd.Write(payload); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(fwd, reply); err != nil {
			b.Fatal(err)
		}
	}
}
