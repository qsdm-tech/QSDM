package chain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/internal/pulse"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// TestPulseJoinBlockTiming times a block of 500 PULSE joins from fresh keys on a producer (ProduceBlock) and on a
// follower that stores receipts, as every node does (TryAppendExternalBlock), with 1,000, 5,000 and 10,000 members
// (and their accounts) already in the state: the 2026-11-19 report's attack. It is a measurement, not a check: it
// runs only with QSDM_PULSE_TIMING=1 and uses nothing newer than edc3fd6, so the same file times both builds.
func TestPulseJoinBlockTiming(t *testing.T) {
	if os.Getenv("QSDM_PULSE_TIMING") != "1" {
		t.Skip("set QSDM_PULSE_TIMING=1 to time a block of joins")
	}
	t.Cleanup(func() { pulseParams.Store(nil) })
	poolKey, _ := pulse.NewKeyPair()
	if err := SetPulseParams(PulseParams{ActivationHeight: 10, PayeeEpochCapDust: 1 << 60, ReclaimAfterBlocks: 100,
		Pools: []pulse.PoolEntry{{ID: poolKey.ID(), PublicKey: hex.EncodeToString(poolKey.Pub.Bytes())}}}); err != nil {
		t.Fatal(err)
	}
	pool := string(poolKey.ID())
	const joins = 500
	var txs []*mempool.Tx
	for i := 0; i < joins; i++ {
		k, err := pulse.NewKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(PulseAction{Op: "join", Pool: pool})
		tx := &mempool.Tx{ID: fmt.Sprintf("join-%d", i), Sender: string(k.ID()), ContractID: PulseContractID,
			Payload: payload, PublicKey: hex.EncodeToString(k.Pub.Bytes())}
		sig, err := k.Sign("", PulseTxSigningBytes(tx))
		if err != nil {
			t.Fatal(err)
		}
		tx.Signature = hex.EncodeToString(sig)
		txs = append(txs, tx)
	}
	world := func(members int) *EnrollmentAwareApplier {
		accounts := NewAccountStore()
		aware := NewEnrollmentAwareApplier(accounts, NewEnrollmentApplier(accounts, enrollment.NewInMemoryState()))
		aware.SetHeightFn(func() uint64 { return 20 })
		ps := NewPulseStateStore()
		for i := 0; i < members; i++ {
			s := sha256.Sum256([]byte(fmt.Sprintf("member-%d", i)))
			addr := hex.EncodeToString(s[:])
			ps.members[addr] = pool
			accounts.accounts[addr] = &Account{Address: addr, Nonce: 1}
		}
		aware.SetPulseStateStore(ps)
		return aware
	}
	for _, members := range []int{1000, 5000, 10000} {
		srcPool := mempool.New(mempool.DefaultConfig())
		for _, tx := range txs {
			cp := *tx
			if err := srcPool.Add(&cp); err != nil {
				t.Fatal(err)
			}
		}
		src := NewBlockProducer(srcPool, world(members), DefaultProducerConfig())
		start := time.Now()
		blk, err := src.ProduceBlock()
		produce := time.Since(start)
		srcPool.Stop()
		if err != nil {
			t.Fatal(err)
		}
		if len(blk.Transactions) != joins {
			t.Fatalf("block holds %d joins, want %d", len(blk.Transactions), joins)
		}
		dstPool := mempool.New(mempool.DefaultConfig())
		dst := NewBlockProducer(dstPool, world(members), DefaultProducerConfig())
		dst.SetAppendReceiptStore(NewReceiptStore())
		start = time.Now()
		if err := dst.TryAppendExternalBlock(blk); err != nil {
			t.Fatal(err)
		}
		follow := time.Since(start)
		dstPool.Stop()
		t.Logf("TIMING members=%d joins=%d produce=%v follow=%v", members, joins, produce.Round(time.Millisecond),
			follow.Round(time.Millisecond))
	}
}
