package netutil

import "testing"

func TestNetworkForIPPreference(t *testing.T) {
	tests := []struct {
		name       string
		preference string
		want       string
		wantErr    bool
	}{
		{name: "auto default", preference: IPPreferenceAuto, want: "tcp"},
		{name: "ipv4", preference: IPPreferenceIPv4, want: "tcp4"},
		{name: "ipv6", preference: IPPreferenceIPv6, want: "tcp6"},
		{name: "uppercase rejected", preference: "IPv4", wantErr: true},
		{name: "unknown rejected", preference: "dual", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NetworkForIPPreference(tt.preference)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NetworkForIPPreference(%q) error = %v, wantErr %v", tt.preference, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("NetworkForIPPreference(%q) = %q, want %q", tt.preference, got, tt.want)
			}
		})
	}
}
