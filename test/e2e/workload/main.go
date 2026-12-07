// Command workload generates the TCP traffic that the end-to-end tests measure.
//
//	workload serve   # bulk transfers on :8080, connections reset by the server on :8081
//	workload client --server server --closed closed:80
//	workload iflink  # prints the host-side interface index of eth0, to inject faults with tc
//
// The client repeats three exchanges: it downloads a bulk transfer, opens a connection that the
// server resets, and connects to an address where nothing listens (refused).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: workload serve|client|iflink [flags]")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run(cmd string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch cmd {
	case "serve":
		return serve(ctx, args)
	case "client":
		return client(ctx, args)
	case "iflink":
		return iflink(os.Stdout)
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func serve(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	bulkAddr := fs.String("bulk-addr", ":8080", "address that sends --bulk-bytes to every connection")
	bulkBytes := fs.Int("bulk-bytes", 256<<10, "bytes sent per bulk connection")
	resetAddr := fs.String("reset-addr", ":8081", "address that resets every connection")
	_ = fs.Parse(args)

	payload := make([]byte, *bulkBytes)
	bulk, err := listen(ctx, *bulkAddr)
	if err != nil {
		return err
	}
	reset, err := listen(ctx, *resetAddr)
	if err != nil {
		return err
	}
	go acceptLoop(bulk, func(c *net.TCPConn) {
		_ = c.SetDeadline(time.Now().Add(30 * time.Second))
		_, _ = c.Write(payload)
	})
	go acceptLoop(reset, func(c *net.TCPConn) {
		_ = c.SetLinger(0) // Close sends RST instead of FIN
	})
	log.Printf("serving bulk on %s, resets on %s", *bulkAddr, *resetAddr)
	<-ctx.Done()
	_ = bulk.Close()
	_ = reset.Close()
	return ctx.Err()
}

func listen(ctx context.Context, addr string) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", addr)
}

func acceptLoop(ln net.Listener, handle func(*net.TCPConn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			tc := c.(*net.TCPConn)
			handle(tc)
			_ = tc.Close()
		}()
	}
}

func client(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("client", flag.ExitOnError)
	server := fs.String("server", "server", "host of the server")
	closed := fs.String("closed", "closed:80", "address where nothing listens")
	interval := fs.Duration("interval", 200*time.Millisecond, "pause between rounds")
	_ = fs.Parse(args)

	bulkAddr := net.JoinHostPort(*server, "8080")
	resetAddr := net.JoinHostPort(*server, "8081")
	var rounds, bulkErrs, resets, refused int
	report := time.NewTicker(30 * time.Second)
	defer report.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-report.C:
			log.Printf("rounds=%d bulk_errors=%d resets=%d refused=%d", rounds, bulkErrs, resets, refused)
		case <-time.After(*interval):
		}
		rounds++
		if err := download(ctx, bulkAddr); err != nil {
			bulkErrs++
		}
		if err := download(ctx, resetAddr); isReset(err) {
			resets++
		}
		if c, err := dial(ctx, *closed); err == nil {
			_ = c.Close()
		} else if errors.Is(err, syscall.ECONNREFUSED) {
			refused++
		}
	}
}

func dial(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 3 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}

// download reads everything the server sends.
func download(ctx context.Context, addr string) error {
	c, err := dial(ctx, addr)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	_, err = io.Copy(io.Discard, c)
	return err
}

func isReset(err error) bool {
	return errors.Is(err, syscall.ECONNRESET)
}

// iflink prints the interface index of the peer of eth0: the host side of the pod's veth.
func iflink(w io.Writer) error {
	b, err := os.ReadFile("/sys/class/net/eth0/iflink")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, strings.TrimSpace(string(b)))
	return err
}
