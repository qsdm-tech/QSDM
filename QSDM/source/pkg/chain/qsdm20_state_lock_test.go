package chain

import (
	"strings"
	"testing"
	"time"
)

// Launch audit low 20: a read section of QSDM20StateStore releases its read
// lock even when it panics. A leaked read lock would block the next token
// apply, and with it block production, for good. A nil token in the store
// makes each section panic while it holds the lock; a store built by applies
// never holds one, so the test needs no hook in production code. After the
// panic the write lock must be free at once, and a token apply
// (ApplyEconomicTxAtHeight) must complete. Token and ChainReplayClone
// released with defer before; they are controls.
func TestQSDM20ReadSectionsReleaseTheLockOnPanic(t *testing.T) {
	nilID := strings.Repeat("7", 64)
	for _, c := range []struct {
		name string
		read func(r *qsdm20Rig, w qsdm20Wallet)
	}{
		{"CheckEconomicTx, through CheckQSDM20Tx", func(r *qsdm20Rig, w qsdm20Wallet) {
			_ = r.aware.CheckQSDM20Tx(w.signedTx(r.t, 0, QSDM20MinFeeDust, qsdm20Transfer(nilID, qsdm20HexB, "1")))
		}},
		{"Tokens", func(r *qsdm20Rig, _ qsdm20Wallet) { r.tokens.Tokens() }},
		{"Holders", func(r *qsdm20Rig, _ qsdm20Wallet) { r.tokens.Holders(nilID) }},
		{"BalancesOf", func(r *qsdm20Rig, w qsdm20Wallet) { r.tokens.BalancesOf(w.address) }},
		{"RestoreFromChainReplay, the source's lock", func(r *qsdm20Rig, _ qsdm20Wallet) {
			_ = NewQSDM20StateStore().RestoreFromChainReplay(r.tokens)
		}},
		{"Token (control)", func(r *qsdm20Rig, _ qsdm20Wallet) { r.tokens.Token(nilID) }},
		{"ChainReplayClone (control)", func(r *qsdm20Rig, _ qsdm20Wallet) { r.tokens.ChainReplayClone() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newQSDM20Rig(t, 1)
			w := r.wallet(1)
			r.tokens.mu.Lock()
			r.tokens.tokens[nilID] = nil
			r.tokens.mu.Unlock()
			if !qsdm20Panics(func() { c.read(r, w) }) {
				t.Fatal("the read did not panic on a nil token: the test lost its point")
			}
			if !r.tokens.mu.TryLock() {
				t.Fatal("the read lock is still held after the panic")
			}
			delete(r.tokens.tokens, nilID)
			r.tokens.mu.Unlock()

			create := w.signedTx(t, 0, QSDM20MinFeeDust, qsdm20Create("AFTER", "After the panic", 0, "5", "5", QSDM20MintNone, ""))
			done := make(chan error, 1)
			go func() { done <- r.tokens.ApplyEconomicTxAtHeight(create, r.accounts, 1) }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("ApplyEconomicTxAtHeight after the panic: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("ApplyEconomicTxAtHeight did not complete after the panic")
			}
			if tok, ok := r.tokens.Token(QSDM20TokenID(w.address, 0)); !ok || tok.Supply != "5" {
				t.Fatalf("token after the apply: %+v (found %v)", tok, ok)
			}
		})
	}
}

// qsdm20Panics runs f and reports whether it panicked; the panic is
// recovered.
func qsdm20Panics(f func()) (panicked bool) {
	defer func() { panicked = recover() != nil }()
	f()
	return false
}
