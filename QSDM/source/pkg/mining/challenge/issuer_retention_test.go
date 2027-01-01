package challenge

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

type retentionSigner struct{ fail bool }

func (s *retentionSigner) SignerID() string { return "retention-test" }
func (s *retentionSigner) Sign([]byte) ([]byte, error) {
	if s.fail {
		return nil, errors.New("no signature")
	}
	return []byte{1}, nil
}

func retentionIssuer(t *testing.T, clock *time.Time) (*Issuer, *retentionSigner) {
	t.Helper()
	s := &retentionSigner{}
	n := uint64(0)
	i, err := NewIssuer(s, WithClock(func() time.Time { return *clock }), WithRand(func(b []byte) error {
		n++
		binary.BigEndian.PutUint64(b, n)
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	return i, s
}

// The retained nonces expire in issue order, and the number kept is bounded.
func TestIssuerRetention(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	i, s := retentionIssuer(t, &now)
	first, err := i.Issue()
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(60 * time.Second)
	second, _ := i.Issue()
	now = now.Add(60 * time.Second)
	if !i.RecentlyIssued(first.Nonce) || !i.RecentlyIssued(second.Nonce) {
		t.Fatal("a nonce was forgotten within the retention window")
	}
	now = now.Add(time.Second)
	if i.RecentlyIssued(first.Nonce) || !i.RecentlyIssued(second.Nonce) {
		t.Fatal("only the first nonce is older than the retention window")
	}

	s.fail = true
	if _, err := i.Issue(); err == nil {
		t.Fatal("a failing signer must fail the challenge")
	}
	s.fail = false
	if len(i.seen) != 1 {
		t.Fatalf("%d nonces held after a rolled back one, want 1", len(i.seen))
	}

	i.maxRetained = 50
	var last Challenge
	for k := 0; k < 500; k++ {
		last, _ = i.Issue()
	}
	if len(i.seen) > 50 || len(i.queue)-i.head > 50 || !i.RecentlyIssued(last.Nonce) || i.RecentlyIssued(second.Nonce) {
		t.Fatalf("%d nonces held, limit 50", len(i.seen))
	}
	if len(i.queue) > 200 {
		t.Fatalf("the queue holds %d entries for 50 nonces", len(i.queue))
	}
	now = now.Add(time.Hour)
	if i.RecentlyIssued(last.Nonce) || len(i.seen) != 0 || len(i.queue) != 0 {
		t.Fatalf("%d nonces and %d queue entries left after an hour", len(i.seen), len(i.queue))
	}
}

// Minting must not look at every retained nonce.
func BenchmarkIssueWith50kRetained(b *testing.B) {
	now := time.Unix(1_800_000_000, 0)
	i, err := NewIssuer(&retentionSigner{}, WithClock(func() time.Time { return now }))
	if err != nil {
		b.Fatal(err)
	}
	for k := 0; k < 50_000; k++ {
		if _, err := i.Issue(); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for k := 0; k < b.N; k++ {
		if _, err := i.Issue(); err != nil {
			b.Fatal(err)
		}
	}
}
