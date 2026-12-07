// Command load opens TCP connections over loopback at a fixed rate and reports the rate it
// reached and the connect latency. test/bench/run.sh runs it with and without the agent.
//
//	load -rate 10000 -duration 30s
//
// Each connection is a connect, a 1 KiB response from the server and a close, so every
// connection passes through the kernel paths tcplens hooks (state changes, connect latency,
// RTT samples). Connections go to -targets loopback addresses (127.0.0.2, 127.0.0.3, ...) so
// that TIME_WAIT sockets do not exhaust the ephemeral ports.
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
	flag.Parse()

	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	go serve(ln)

	addrs := make([]string, *targets)
	for i := range addrs {
		addrs[i] = fmt.Sprintf("127.0.0.%d:%d", i+2, *port)
	}
	r := run(addrs, *rate, *duration, *workers)
	_ = ln.Close()
	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		log.Fatal(err)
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

func run(addrs []string, rate int, duration time.Duration, workers int) result {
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
				t0 := time.Now()
				c, err := net.DialTimeout("tcp", addrs[i%len(addrs)], 2*time.Second)
				if err != nil {
					errs.Add(1)
					continue
				}
				local = append(local, time.Since(t0))
				_, _ = io.Copy(io.Discard, c)
				_ = c.Close()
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
