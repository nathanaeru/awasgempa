package pushendpoint

import (
	"strings"
	"testing"
)

func TestHostSet(t *testing.T) {
	valid := make([]string, 32)
	for i := range valid {
		valid[i] = "push.example.test"
	}
	if _, ok := HostSet(valid); !ok {
		t.Fatal("32 valid hosts rejected")
	}
	for _, hosts := range [][]string{
		nil, append(valid, "push.example.test"), {"push.example.test", "bad.123"},
		{"Push.example.test"}, {"127.0.0.1"}, {"push.example.test."}, {"localhost"},
	} {
		if _, ok := HostSet(hosts); ok {
			t.Errorf("accepted hosts %v", hosts)
		}
	}
}

func TestEndpointPolicy(t *testing.T) {
	hosts, ok := HostSet([]string{"push.example.test"})
	if !ok {
		t.Fatal("valid host rejected")
	}
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"https://push.example.test/path", true},
		{"https://push.example.test:443/a?b=c", true},
		{"https://push.example.test", false}, {"https://push.example.test/", false},
		{"https://push.example.test//", false}, {"https://push.example.test/../a", false},
		{"https://push.example.test/%2e%2e/a", false}, {"https://push.example.test:/a", false},
		{"https://push.example.test:8443/a", false}, {"https://Push.example.test/a", false},
		{"https://push.example.test/a#", false}, {"https://push.example.test/a b", false},
		{"https://other.example.test/a", false}, {"http://push.example.test/a", false},
		{"https://push.example.test/" + strings.Repeat("a", MaxEndpointLen), false},
	} {
		if got := Valid(tc.raw, hosts); got != tc.want {
			t.Errorf("Valid(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
