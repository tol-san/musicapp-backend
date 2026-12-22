package catalog

import (
	"context"
	"testing"
)

func TestRankingWaiters(t *testing.T) {
	s := New(nil)
	// A request can stop waiting without cancelling another listener's read.
	c := &rankingRead{done: make(chan struct{})}
	s.rankings.pending.Store("uncached:top", c)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.ranking(ctx, "top", ""); err != context.Canceled {
		t.Fatal(err)
	}
	c.data = []byte("[1]")
	close(c.done)
	data, err := s.ranking(t.Context(), "top", "")
	if err != nil || string(data) != "[1]" || s.RankingStats()["coalesced"] != 2 {
		t.Fatal(string(data), err)
	}
}
