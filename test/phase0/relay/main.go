// relay forwards local Minecraft traffic to the disposable fixture.
package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"sync"
	"time"
)

const localAddress = "127.0.0.1:25570"

var helperName = regexp.MustCompile(`^percycraft-phase0-[0-9a-f]{8}-manual$`)

func bridge(parent context.Context, conn net.Conn, container string) error {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", container, "nc", "-n", "127.0.0.1", "25570")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	finished := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(in, conn); finished <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, out); finished <- struct{}{} }()
	copies := 2
	select {
	case <-finished:
		copies--
	case <-ctx.Done():
	}
	// A disconnect ends the probe session, not just one half of it.
	_ = conn.Close()
	_ = in.Close()
	_ = out.Close()
	cancel()
	for range copies {
		<-finished
	}
	_ = cmd.Wait()
	return nil
}

func serve(ctx context.Context, container string, smoke bool) error {
	addr := localAddress
	if smoke {
		addr = "127.0.0.1:0"
	}
	listener, err := net.Listen("tcp4", addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	if smoke {
		if err := checkTransport(ctx, listener, container, checkLogin); err != nil {
			return err
		}
		log.Print("PASS: local relay delivered a native encryption request")
		if err := checkTransport(ctx, listener, container, checkStatus); err != nil {
			return err
		}
		log.Print("PASS: local relay delivered unauthenticated status and pong")
		return nil
	}
	log.Printf("Vanilla probe ready at %s; press Ctrl+C to remove the fixture", localAddress)
	connections := make(chan struct{}, 8)
	var workers sync.WaitGroup
	workerCtx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		workers.Wait()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case connections <- struct{}{}:
			workers.Go(func() {
				defer func() { <-connections }()
				if err := bridge(workerCtx, conn, container); err != nil {
					log.Print(err)
				}
			})
		default:
			_ = conn.Close()
		}
	}
}

func main() {
	smoke := len(os.Args) == 3 && os.Args[2] == "--check"
	if (len(os.Args) != 2 && !smoke) || !helperName.MatchString(os.Args[1]) {
		log.Fatal("usage: relay percycraft-phase0-<project-id>-manual [--check]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := serve(ctx, os.Args[1], smoke); err != nil {
		log.Fatal(err)
	}
}
