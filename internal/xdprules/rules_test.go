package xdprules

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	rules, err := Parse(strings.NewReader(`
# office and partners
203.0.113.0/24
block 198.51.100.7   # one host
allow 10.0.0.0/8
block 2001:db8::1/32
allow ::ffff:192.0.2.0/120
203.0.113.9/24       # same prefix as line 3: last action wins
`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Rule{
		{netip.MustParsePrefix("203.0.113.0/24"), Block},
		{netip.MustParsePrefix("198.51.100.7/32"), Block},
		{netip.MustParsePrefix("10.0.0.0/8"), Allow},
		{netip.MustParsePrefix("2001:db8::/32"), Block},
		{netip.MustParsePrefix("192.0.2.0/24"), Allow},
	}
	if len(rules) != len(want) {
		t.Fatalf("rules = %v, want %v", rules, want)
	}
	for i := range want {
		if rules[i] != want[i] {
			t.Errorf("rule %d = %v, want %v", i, rules[i], want[i])
		}
	}
}

func TestParseErrors(t *testing.T) {
	_, err := Parse(strings.NewReader("drop 1.2.3.4\nblock\n1.2.3.4/33\nblock 1.2.3.4 extra\nfe80::1%eth0\n"))
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"line 1: unknown action", "line 2:", "line 3:", "line 4:", "line 5:"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestReadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules")
	if err := os.WriteFile(path, []byte("allow 10.0.0.0/8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, err := ReadFile(path)
	if err != nil || len(rules) != 1 || rules[0].Action != Allow || rules[0].Action.String() != "allow" {
		t.Errorf("ReadFile = %v, %v", rules, err)
	}
	if _, err := ReadFile(path + ".missing"); err == nil {
		t.Error("missing file accepted")
	}
}
