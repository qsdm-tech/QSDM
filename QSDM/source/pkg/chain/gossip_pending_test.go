package chain

import (
	"fmt"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// A gossiped transaction that leaves the pool, in whatever way, must not hold
// its sender's nonce or balance: the sender's next transfer is admitted without
// a restart.
func TestGossipPendingFollowsThePool(t *testing.T) {
	type env struct {
		accounts *AccountStore
		pool     *mempool.Mempool
	}
	commit := func(n uint64) func(env) {
		return func(e env) {
			for ; n > 0; n-- {
				tx, ok := e.pool.Pop()
				if !ok {
					t.Fatal("pool is empty")
				}
				if err := e.accounts.ApplyTx(tx); err != nil {
					t.Fatalf("apply %s: %v", tx.ID, err)
				}
			}
		}
	}
	for _, c := range []struct {
		name     string
		leave    func(env)
		next     uint64  // the nonce the sender may use now
		reserved float64 // held by what is still in the pool
	}{
		{"nothing leaves", func(env) {}, 2, 20},
		{"all evicted by age", func(e env) { time.Sleep(20 * time.Millisecond); e.pool.EvictStale() }, 0, 0},
		{"first one evicted", func(e env) { e.pool.Remove("tx0") }, 0, 10},
		{"second one evicted", func(e env) { e.pool.Remove("tx1") }, 1, 10},
		{"all drained, block never made", func(e env) { e.pool.Drain(10) }, 0, 0},
		{"first one committed", commit(1), 2, 10},
		{"all committed", commit(2), 2, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := env{NewAccountStore(), mempool.New(mempool.Config{MaxSize: 10, MaxTxAge: 10 * time.Millisecond, EvictInterval: time.Hour})}
			e.accounts.Credit("alice", 100)
			gv := NewGossipValidator(nil, NewTxValidator(e.accounts), DefaultGossipValidationConfig())
			send := func(id string, nonce uint64, amount float64) (GossipVerdict, error) {
				return gv.HandleIncoming(e.pool, &SignedTx{Tx: &mempool.Tx{
					ID: id, Sender: "alice", Recipient: "bob", Amount: amount, Fee: 1, Nonce: nonce,
				}})
			}
			for nonce := uint64(0); nonce < 2; nonce++ {
				if v, err := send(fmt.Sprintf("tx%d", nonce), nonce, 9); v != GossipAccepted {
					t.Fatalf("tx%d: %v %v", nonce, v, err)
				}
			}
			c.leave(e)

			// Everything the sender has and the pool does not hold is available.
			acc, _ := e.accounts.Get("alice")
			free := acc.Balance - c.reserved
			if v, err := send("too-much", c.next, free); v == GossipAccepted {
				t.Fatalf("a transfer above the free balance %v was accepted (%v)", free, err)
			}
			if v, err := send("next", c.next, free-1); v != GossipAccepted {
				t.Fatalf("nonce %d with the free balance %v: %v %v", c.next, free, v, err)
			}
		})
	}
}
