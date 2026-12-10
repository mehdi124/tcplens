// Command load generates traffic over loopback at a fixed rate and reports the rate it reached
// and the latency. test/bench/run.sh runs it with and without the agent.
//
//	load -rate 10000 -duration 30s
//	load -mode dns -rate 5000 -duration 30s
//
// In tcp mode (the default) each connection is a connect, a 1 KiB response from the server and
// a close, so every connection passes through the kernel paths tcplens hooks (state changes,
// connect latency, RTT samples). Connections go to -targets loopback addresses (127.0.0.2,
// 127.0.0.3, ...) so that TIME_WAIT sockets do not exhaust the ephemeral ports.
//
// In dns mode each request is a DNS query over UDP to a responder on port 53 of those
// addresses, which answers at once, so every request passes through the DNS latency hooks.
// Port 53 needs root.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	Mode         string  `json:"mode"`
	TargetRate   int     `json:"target_rate"`
	Rate         float64 `json:"rate"`
	Connections  int64   `json:"connections"`
	Errors       int64   `json:"errors"`
	ConnectP50Us float64 `json:"connect_p50_us"`
	ConnectP99Us float64 `json:"connect_p99_us"`
	DurationSec  float64 `json:"duration_sec"`
}

func main() {
	rate := flag.Int("rate", 10000, "connections per second")
	duration := flag.Duration("duration", 30*time.Second, "how long to run")
	targets := flag.Int("targets", 32, "loopback addresses to connect to")
	port := flag.Int("port", 8080, "server port; keep it outside the ephemeral port range")
	workers := flag.Int("workers", 64, "concurrent clients")
	mode := flag.String("mode", "tcp", "tcp (connections) or dns (DNS queries over UDP)")
	flag.Parse()

	var (
		r    result
		stop func()
	)
	switch *mode {
	case "tcp":
		ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", *port))
		if err != nil {
			log.Fatal(err)
		}
		go serve(ln)
		stop = func() { _ = ln.Close() }
		r = run(targetAddrs(*targets, *port), *rate, *duration, *workers, connectOnce)
	case "dns":
		// One responder per address: a socket bound to 0.0.0.0 would answer from 127.0.0.1,
		// which the clients' connected sockets drop.
		addrs := targetAddrs(*targets, 53)
		conns := make([]net.PacketConn, 0, len(addrs))
		for _, a := range addrs {
			pc, err := net.ListenPacket("udp", a)
			if err != nil {
				log.Fatal(err)
			}
			conns = append(conns, pc)
			go serveDNS(pc)
		}
		stop = func() {
			for _, pc := range conns {
				_ = pc.Close()
			}
		}
		r = run(addrs, *rate, *duration, *workers, newDNSClient())
	default:
		log.Fatalf("unknown -mode %q", *mode)
	}
	stop()
	r.Mode = *mode
	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		log.Fatal(err)
	}
}

func targetAddrs(n, port int) []string {
	addrs := make([]string, n)
	for i := range addrs {
		addrs[i] = fmt.Sprintf("127.0.0.%d:%d", i+2, port)
	}
	return addrs
}

// request sends one request to addr and returns the time until the connection was set up (tcp)
// or the answer arrived (dns).
type request func(addr string) (time.Duration, error)

func connectOnce(addr string) (time.Duration, error) {
	t0 := time.Now()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return 0, err
	}
	d := time.Since(t0)
	_, _ = io.Copy(io.Discard, c)
	_ = c.Close()
	return d, nil
}

// dnsQuery is a query for example.com, type A, with recursion desired; bytes 0-1 are the id.
var dnsQuery = []byte{0, 0, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0,
	7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0, 0, 1, 0, 1}

func serveDNS(pc net.PacketConn) {
	buf := make([]byte, 512)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if n < 12 {
			continue
		}
		buf[2] |= 0x80 // QR: a response, rcode 0
		_, _ = pc.WriteTo(buf[:n], from)
	}
}

// newDNSClient returns a request that sends one query from a new UDP socket per request, as
// stub resolvers do, so each query has its own source port.
func newDNSClient() request {
	var id atomic.Uint32
	return func(addr string) (time.Duration, error) {
		c, err := net.Dial("udp", addr)
		if err != nil {
			return 0, err
		}
		defer c.Close()
		q := slices.Clone(dnsQuery)
		v := uint16(id.Add(1))
		q[0], q[1] = byte(v>>8), byte(v)
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		t0 := time.Now()
		if _, err := c.Write(q); err != nil {
			return 0, err
		}
		buf := make([]byte, 512)
		if _, err := c.Read(buf); err != nil {
			return 0, err
		}
		return time.Since(t0), nil
	}
}

func serve(ln net.Listener) {
	payload := make([]byte, 1024)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			_, _ = c.Write(payload)
			_ = c.Close()
		}()
	}
}

func run(addrs []string, rate int, duration time.Duration, workers int, do request) result {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()

	// A token per connection, paced at rate; workers take tokens and connect.
	tokens := make(chan struct{}, workers)
	go func() {
		defer close(tokens)
		interval := time.Second / time.Duration(rate)
		next := time.Now()
		for ctx.Err() == nil {
			next = next.Add(interval)
			if d := time.Until(next); d > 0 {
				time.Sleep(d)
			}
			select {
			case tokens <- struct{}{}:
			case <-ctx.Done():
			}
		}
	}()

	var (
		conns, errs atomic.Int64
		mu          sync.Mutex
		latencies   []time.Duration
		wg          sync.WaitGroup
	)
	start := time.Now()
	for w := range workers {
		wg.Go(func() {
			var local []time.Duration
			i := w
			for range tokens {
				i++
				d, err := do(addrs[i%len(addrs)])
				if err != nil {
					errs.Add(1)
					continue
				}
				local = append(local, d)
				conns.Add(1)
			}
			mu.Lock()
			latencies = append(latencies, local...)
			mu.Unlock()
		})
	}
	wg.Wait()
	elapsed := time.Since(start).Seconds()

	slices.Sort(latencies)
	return result{
		TargetRate:   rate,
		Rate:         float64(conns.Load()) / elapsed,
		Connections:  conns.Load(),
		Errors:       errs.Load(),
		ConnectP50Us: percentile(latencies, 0.50),
		ConnectP99Us: percentile(latencies, 0.99),
		DurationSec:  elapsed,
	}
}

func percentile(sorted []time.Duration, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return float64(sorted[int(q*float64(len(sorted)-1))].Microseconds())
}
