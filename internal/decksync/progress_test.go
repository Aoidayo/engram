package decksync

import (
	"testing"
	"time"

	"git.nite07.com/nite/engram/internal/store"
)

func TestStableReviewOrderUsesUTCThenPublicID(t *testing.T) {
	when := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reviews := []store.Review{
		{PublicID: "b", ReviewedAt: when.In(time.FixedZone("east", 8*60*60))},
		{PublicID: "c", ReviewedAt: when.Add(time.Second)},
		{PublicID: "a", ReviewedAt: when.In(time.FixedZone("west", -8*60*60))},
	}
	stableReviewOrder(reviews)
	if got := []string{reviews[0].PublicID, reviews[1].PublicID, reviews[2].PublicID}; got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("order = %v, want [a b c]", got)
	}
}
