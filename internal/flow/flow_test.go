package flow

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestStateString(t *testing.T) {
	tests := []struct {
		state State
		want  string
	}{
		{StateEstablished, "ESTABLISHED"},
		{StateSynSent, "SYN_SENT"},
		{StateCloseWait, "CLOSE_WAIT"},
		{StateNewSynRecv, "NEW_SYN_RECV"},
		{0, "UNKNOWN"},
		{200, "UNKNOWN"},
	}
	for _, tt := range tests {
		if got := tt.state.String(); got != tt.want {
			t.Errorf("State(%d).String() = %q, want %q", tt.state, got, tt.want)
		}
	}
}

func TestKeyString(t *testing.T) {
	k := Key{
		Local: netip.MustParseAddr("10.0.0.1"), LocalPort: 41000,
		Remote: netip.MustParseAddr("2001:db8::1"), RemotePort: 443,
		Tag: uint8(StateEstablished),
	}
	want := "10.0.0.1:41000 -> [2001:db8::1]:443 [1]"
	if got := k.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestClassify(t *testing.T) {
	r := DefaultEphemeralRange
	tests := []struct {
		name     string
		local    uint16
		remote   uint16
		wantPort uint16
		wantRole Role
	}{
		{"client to https", 45000, 443, 443, RoleClient},
		{"server for postgres", 5432, 51234, 5432, RoleServer},
		{"both ephemeral", 40000, 50000, 40000, RoleUnknown},
		{"neither ephemeral", 8080, 9090, 8080, RoleUnknown},
		{"range edges", 32768, 60999, 32768, RoleUnknown},
		{"just outside range", 32767, 61000, 32767, RoleUnknown},
		// The kernel zeroes the client's port; this decides even inside the ephemeral range.
		{"kernel: client", 0, 40000, 40000, RoleClient},
		{"kernel: server", 40000, 0, 40000, RoleServer},
		{"kernel: client to low port", 0, 443, 443, RoleClient},
		{"kernel: server on low port", 5432, 0, 5432, RoleServer},
		{"both zero", 0, 0, 0, RoleUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			port, role := r.Classify(tt.local, tt.remote)
			if port != tt.wantPort || role != tt.wantRole {
				t.Errorf("Classify(%d, %d) = (%d, %s), want (%d, %s)",
					tt.local, tt.remote, port, role, tt.wantPort, tt.wantRole)
			}
		})
	}
}

func TestParseEphemeralRange(t *testing.T) {
	tests := []struct {
		in      string
		want    EphemeralRange
		wantErr bool
	}{
		{in: "32768\t60999\n", want: EphemeralRange{32768, 60999}},
		{in: "1024 65535", want: EphemeralRange{1024, 65535}},
		{in: "", wantErr: true},
		{in: "1024", wantErr: true},
		{in: "a 2", wantErr: true},
		{in: "1 b", wantErr: true},
		{in: "70000 80000", wantErr: true},
		{in: "5000 4000", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ParseEphemeralRange(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseEphemeralRange(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && got != tt.want {
			t.Errorf("ParseEphemeralRange(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestLoadEphemeralRange(t *testing.T) {
	dir := t.TempDir()

	got, err := LoadEphemeralRange(filepath.Join(dir, "missing"))
	if err != nil || got != DefaultEphemeralRange {
		t.Errorf("missing file: got %+v, %v; want default range, nil", got, err)
	}

	path := filepath.Join(dir, "range")
	if err := os.WriteFile(path, []byte("20000\t30000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = LoadEphemeralRange(path)
	if err != nil || got != (EphemeralRange{20000, 30000}) {
		t.Errorf("valid file: got %+v, %v", got, err)
	}

	if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEphemeralRange(path); err == nil {
		t.Error("invalid file: expected an error")
	}
}

func TestConnectResultString(t *testing.T) {
	tests := map[ConnectResult]string{
		ConnectOK: "ok", ConnectRefused: "refused", ConnectTimeout: "timeout",
		ConnectUnreachable: "unreachable", ConnectCanceled: "canceled", ConnectError: "error",
		0: "error", 99: "error",
	}
	for r, want := range tests {
		if got := r.String(); got != want {
			t.Errorf("ConnectResult(%d) = %q, want %q", r, got, want)
		}
	}
}

func TestResetDirectionString(t *testing.T) {
	for d, want := range map[ResetDirection]string{ResetSent: "sent", ResetReceived: "received", 0: "unknown"} {
		if got := d.String(); got != want {
			t.Errorf("ResetDirection(%d) = %q, want %q", d, got, want)
		}
	}
}
