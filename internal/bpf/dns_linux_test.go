//go:build linux

package bpf

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"
)

// dnsMessage builds a DNS header with one question for example.com.
func dnsMessage(id uint16, response bool, rcode uint8) []byte {
	msg := make([]byte, 12, 29)
	binary.BigEndian.PutUint16(msg[0:], id)
	flags := uint16(0x0100) // recursion desired
	if response {
		flags |= 0x8000 | uint16(rcode&0xf)
	}
	binary.BigEndian.PutUint16(msg[2:], flags)
	binary.BigEndian.PutUint16(msg[4:], 1) // one question
	msg = append(msg, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0, 0, 1, 0, 1)
	return msg
}

// dnsServer answers on port 53 of the loopback address after delay with rcode, unless id is
// in silent.
func dnsServer(t *testing.T, fam family, delay time.Duration, rcode uint8, silent map[uint16]bool) netip.AddrPort {
	t.Helper()
	network := "udp4"
	if fam.ip.Is6() {
		network = "udp6"
	}
	conn, err := net.ListenUDP(network, net.UDPAddrFromAddrPort(netip.AddrPortFrom(fam.ip, 53)))
	if errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, os.ErrPermission) {
		t.Skipf("cannot listen on port 53: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			id := binary.BigEndian.Uint16(buf)
			if silent[id] {
				continue
			}
			time.Sleep(delay)
			_, _ = conn.WriteToUDPAddrPort(dnsMessage(id, true, rcode), from)
		}
	}()
	return netip.AddrPortFrom(fam.ip, 53)
}

func TestBPFDNSLatency(t *testing.T) {
	forEachModeAndFamily(t, testBPFDNSLatency)
}

func testBPFDNSLatency(t *testing.T, p *Programs, fam family) {
	if p.maps["dns_pending"] == nil {
		t.Skip("dns feature not loaded in this mode")
	}
	const delay = 30 * time.Millisecond
	server := dnsServer(t, fam, delay, 3 /* nxdomain */, map[uint16]bool{0x0bad: true})
	client, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(server))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	for _, id := range []uint16{0x1001, 0x1002} {
		if _, err := client.Write(dnsMessage(id, false, 0)); err != nil {
			t.Fatal(err)
		}
		_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 512)
		if _, err := client.Read(buf); err != nil {
			t.Fatalf("no DNS response: %v", err)
		}
	}
	if _, err := client.Write(dnsMessage(0x0bad, false, 0)); err != nil { // never answered
		t.Fatal(err)
	}

	hists, err := p.DNS()
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, h := range hists {
		if h.Key.Remote != fam.ip || h.Key.RemotePort != 53 || h.Key.LocalPort != 0 {
			continue
		}
		found = true
		if h.Key.Tag != 3 {
			t.Errorf("rcode tag = %d, want 3 (nxdomain)", h.Key.Tag)
		}
		if h.Value.Count() != 2 {
			t.Errorf("requests = %d, want 2", h.Value.Count())
		}
		if mean := time.Duration(h.Value.SumMicros/h.Value.Count()) * time.Microsecond; mean < delay || mean > delay+500*time.Millisecond {
			t.Errorf("mean latency %s, want about %s", mean, delay)
		}
		if h.Key.Cgroup == 0 && cgroupV2() {
			t.Error("no cgroup id recorded for the client socket")
		}
	}
	if !found {
		t.Fatalf("no DNS latency for %s: %+v", fam.ip, hists)
	}

	// The unanswered query is pending until it expires.
	if err := p.expireDNS(monotonicNow() + uint64(time.Second)); err != nil {
		t.Fatal(err)
	}
	timeouts, err := p.counts("dns_timeouts")
	if err != nil {
		t.Fatal(err)
	}
	var n uint64
	for _, c := range timeouts {
		if c.Key.Remote == fam.ip && c.Key.RemotePort == 53 {
			n += c.Value
		}
	}
	if n != 1 {
		t.Errorf("timeouts = %d (%+v), want 1", n, timeouts)
	}
	if got, err := p.DNSTimeouts(); err != nil || len(got) != len(timeouts) {
		t.Errorf("DNSTimeouts() = %v, %v; want the same counters", got, err)
	}
}

// cgroupV2 reports whether the cgroup v2 file system is mounted at /sys/fs/cgroup.
func cgroupV2() bool {
	_, err := os.Stat("/sys/fs/cgroup/cgroup.controllers")
	return err == nil
}
