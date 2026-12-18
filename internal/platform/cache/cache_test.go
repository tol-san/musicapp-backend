package cache

import (
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	var s Store
	if s.clientIP("10.1.0.1", "203.0.113.1") != "10.1.0.1" {
		t.Fatal("trusted forwarded address by default")
	}
	s.TrustedProxy = netip.MustParsePrefix("10.1.0.1/32")
	for _, c := range []struct{ peer, header, want string }{
		{"10.1.0.1", "203.0.113.1", "203.0.113.1"},
		{"10.1.0.2", "203.0.113.1", "10.1.0.2"},
		{"10.1.0.1", "invalid", "10.1.0.1"},
	} {
		if got := s.clientIP(c.peer, c.header); got != c.want {
			t.Errorf("got %s want %s", got, c.want)
		}
	}
}
