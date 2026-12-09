// Package xdprules parses the rules file of the optional XDP packet filter.
//
// One rule per line:
//
//	# comments and blank lines are ignored
//	203.0.113.0/24          block (the default action)
//	block 198.51.100.7      a single address
//	allow 10.0.0.0/8        never rate limited, even inside a blocked prefix
//	block 2001:db8::/32
//
// The longest matching prefix decides, as in a routing table.
package xdprules

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
)

// Action is what a rule does to matching packets.
type Action uint8

// Actions. Their values are the ones the XDP program stores.
const (
	Block Action = 1
	Allow Action = 2
)

func (a Action) String() string {
	switch a {
	case Block:
		return "block"
	case Allow:
		return "allow"
	default:
		return fmt.Sprintf("action(%d)", uint8(a))
	}
}

// Rule applies an action to the source addresses of a prefix.
type Rule struct {
	Prefix netip.Prefix // masked
	Action Action
}

// MaxRules is the most rules per address family the XDP program holds.
const MaxRules = 65536

// Parse reads rules. A prefix listed twice keeps its last action.
func Parse(r io.Reader) ([]Rule, error) {
	var (
		rules []Rule
		index = map[netip.Prefix]int{}
		errs  []error
		v4    int
		line  int
	)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line++
		text, _, _ := strings.Cut(sc.Text(), "#")
		fields := strings.Fields(text)
		if len(fields) == 0 {
			continue
		}
		action := Block
		if len(fields) == 2 {
			switch fields[0] {
			case "block":
			case "allow":
				action = Allow
			default:
				errs = append(errs, fmt.Errorf("line %d: unknown action %q: want block or allow", line, fields[0]))
				continue
			}
			fields = fields[1:]
		}
		if len(fields) != 1 {
			errs = append(errs, fmt.Errorf("line %d: want [block|allow] <address or prefix>", line))
			continue
		}
		prefix, err := parsePrefix(fields[0])
		if err != nil {
			errs = append(errs, fmt.Errorf("line %d: %w", line, err))
			continue
		}
		if i, ok := index[prefix]; ok {
			rules[i].Action = action
			continue
		}
		index[prefix] = len(rules)
		rules = append(rules, Rule{Prefix: prefix, Action: action})
		if prefix.Addr().Is4() {
			v4++
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if v4 > MaxRules || len(rules)-v4 > MaxRules {
		errs = append(errs, fmt.Errorf("more than %d rules for one address family", MaxRules))
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return rules, nil
}

// parsePrefix accepts a prefix or a single address. IPv4-mapped IPv6 addresses are taken as
// IPv4, which is how the packets carry them.
func parsePrefix(s string) (netip.Prefix, error) {
	var p netip.Prefix
	if strings.Contains(s, "/") {
		var err error
		if p, err = netip.ParsePrefix(s); err != nil {
			return netip.Prefix{}, err
		}
	} else {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		if a.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("%s: zones are not allowed", s)
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p.Addr().Is4In6() && p.Bits() >= 96 {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	return p.Masked(), nil
}

// ReadFile parses a rules file.
func ReadFile(path string) ([]Rule, error) {
	f, err := os.Open(path) //nolint:gosec // path is the operator-configured --xdp-rules file
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rules, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return rules, nil
}
