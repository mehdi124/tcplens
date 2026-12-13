//go:build linux

package bpf

import (
	"net"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// requireDrops skips on kernels without drop reasons and loads the programs.
func requireDrops(t *testing.T) *Programs {
	t.Helper()
	requireBPF(t)
	if !kernelHasDropReasons() {
		t.Skip("skb:kfree_skb has no drop reason before Linux 5.17")
	}
	return load(t, AttachTPBTF)
}

// dropsByReason sums the drops between two loopback addresses of fam, by reason name.
func dropsByReason(t *testing.T, p *Programs, fam family) map[string]uint64 {
	t.Helper()
	counts, err := p.Drops()
	if err != nil {
		t.Fatal(err)
	}
	name := DropReasons()
	out := map[string]uint64{}
	for _, c := range counts {
		if c.Key.LocalPort != 0 || c.Key.RemotePort != 0 {
			t.Errorf("drop key has ports: %s", c.Key)
		}
		if c.Key.Local == fam.ip && c.Key.Remote == fam.ip {
			out[name(c.Key.Tag)] += c.Value
		}
	}
	return out
}

// TestBPFCountsNoSocketDrops sends a SYN to a closed port: the kernel resets it and drops the
// SYN with reason no_socket. The packet has no socket, so its flow comes from the IP header.
func TestBPFCountsNoSocketDrops(t *testing.T) {
	p := requireDrops(t)
	for _, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			requireFamily(t, fam)
			ln, err := net.Listen(fam.network, fam.listen)
			if err != nil {
				t.Fatal(err)
			}
			addr := ln.Addr().String()
			_ = ln.Close()
			before := dropsByReason(t, p, fam)
			if c, err := net.Dial(fam.network, addr); err == nil {
				_ = c.Close()
				t.Fatal("dial to a closed port succeeded")
			}
			time.Sleep(50 * time.Millisecond)
			after := dropsByReason(t, p, fam)
			got := after["no_socket"] - before["no_socket"]
			// Some kernels with drop reasons (5.15 with backports) give tcp_v6_rcv none yet: the
			// drop is counted, but as not_specified. tcplens reports what the kernel says.
			if got < 1 && fam.name == "ipv6" && after["not_specified"] > before["not_specified"] {
				t.Skipf("this kernel drops IPv6 SYNs to closed ports without a reason: %v", after)
			}
			if got < 1 {
				t.Errorf("no_socket drops = %d, want at least 1 (all: %v)", got, after)
			}
		})
	}
}

// TestBPFCountsNetfilterDrops drops the SYNs of a connect() in the OUTPUT chain. The packet
// belongs to the connecting socket, so its flow comes from the socket.
func TestBPFCountsNetfilterDrops(t *testing.T) {
	p := requireDrops(t)
	for _, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			requireFamily(t, fam)
			tool := map[string]string{"ipv4": "iptables", "ipv6": "ip6tables"}[fam.name]
			if _, err := exec.LookPath(tool); err != nil {
				t.Skipf("%s not installed", tool)
			}
			ln, err := net.Listen(fam.network, fam.listen)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ln.Close() })
			port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
			rule := []string{"OUTPUT", "-p", "tcp", "--dport", port, "-j", "DROP"}
			if out, err := exec.Command(tool, append([]string{"-I"}, rule...)...).CombinedOutput(); err != nil {
				t.Skipf("%s: %v: %s", tool, err, out)
			}
			t.Cleanup(func() { _ = exec.Command(tool, append([]string{"-D"}, rule...)...).Run() })

			before := dropsByReason(t, p, fam)["netfilter_drop"]
			if c, err := net.DialTimeout(fam.network, ln.Addr().String(), 300*time.Millisecond); err == nil {
				_ = c.Close()
				t.Fatal("dial through a DROP rule succeeded")
			}
			got := dropsByReason(t, p, fam)["netfilter_drop"] - before
			if got < 1 {
				t.Errorf("netfilter_drop drops = %d, want at least 1 (all: %v)", got, dropsByReason(t, p, fam))
			}

			// The dropped SYN came from a socket, so the drop carries its cgroup.
			counts, _ := p.Drops()
			for _, c := range counts {
				if DropReasons()(c.Key.Tag) == "netfilter_drop" && c.Key.Remote == fam.ip && c.Key.Cgroup == 0 {
					t.Errorf("socket drop without cgroup: %s", c.Key)
				}
			}
		})
	}
}

func TestBPFDropReasonsFromKernel(t *testing.T) {
	requireBPF(t)
	if !kernelHasDropReasons() {
		t.Skip("no enum skb_drop_reason before Linux 5.17")
	}
	name := DropReasons()
	seen := map[string]bool{}
	for tag := range DropReasonOther {
		seen[name(uint8(tag))] = true
	}
	for _, want := range []string{"not_specified", "no_socket", "tcp_csum", "netfilter_drop"} {
		if !seen[want] {
			t.Errorf("kernel BTF has no drop reason %q", want)
		}
	}
}
