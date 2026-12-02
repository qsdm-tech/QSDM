package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/internal/pulse"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// rc1119: the boot path (evaluatePersistedState) rebuilds the PULSE state from
// the stored blocks with replayPulseStateFromBlocks and folds it into the state
// root it checks against the blocks' published roots. From the network-rewards
// height an escrow account receives the miner's share only, so the rebuilt
// escrow must record exactly that: recording the whole reward gave a root no
// block published, and a node restarted after the first pooled reward past
// the height could not restore its state.
func TestReplayPulseStateFromBlocksMatchesLiveWithNetworkRewards(t *testing.T) {
	pool, _ := pulse.NewKeyPair()
	member, _ := pulse.NewKeyPair()
	if err := chain.SetPulseParams(chain.PulseParams{ActivationHeight: 10, PayeeEpochCapDust: 1 << 60, ReclaimAfterBlocks: 100,
		Pools: []pulse.PoolEntry{{ID: pool.ID(), PublicKey: hex.EncodeToString(pool.Pub.Bytes())}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chain.SetPulseParams(chain.PulseParams{}) })
	if err := chain.SetNetworkRewards(chain.NetworkRewardsConfig{ActivationHeight: 15, OpsFund: strings.Repeat("a1", 32),
		PlayFund: strings.Repeat("b2", 32), SecurityFund: strings.Repeat("c3", 32)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{}) })

	accounts := chain.NewAccountStore()
	accounts.Credit(chain.MiningRewardFunderAddress, 1000)
	live := chain.NewPulseStateStore()
	aware := chain.NewEnrollmentAwareApplier(accounts, chain.NewEnrollmentApplier(accounts, enrollment.NewInMemoryState()))
	var height uint64
	aware.SetHeightFn(func() uint64 { return height })
	aware.SetPulseStateStore(live)

	var blocks []*chain.Block
	block := func(h uint64, txs ...*mempool.Tx) {
		t.Helper()
		height = h
		for _, tx := range txs {
			if err := aware.ApplyTx(tx); err != nil {
				t.Fatalf("height %d: apply %s: %v", h, tx.ContractID, err)
			}
		}
		blocks = append(blocks, &chain.Block{Height: h, Transactions: txs})
	}
	payload, _ := json.Marshal(chain.PulseAction{Op: "join", Pool: string(pool.ID())})
	join := &mempool.Tx{ID: "join", Sender: string(member.ID()), ContractID: chain.PulseContractID, Payload: payload,
		PublicKey: hex.EncodeToString(member.Pub.Bytes())}
	sig, err := member.Sign("", chain.PulseTxSigningBytes(join))
	if err != nil {
		t.Fatal(err)
	}
	join.Signature = hex.EncodeToString(sig)
	escrow := chain.PulseEscrowAddress(string(pool.ID()), string(member.ID()))
	var nonce uint64
	reward := func(amount float64, id byte) *mempool.Tx {
		t.Helper()
		var pid legacymining.ProofID
		pid[0] = id
		pl, err := legacymining.EncodePayload([]legacymining.ProofID{pid})
		if err != nil {
			t.Fatal(err)
		}
		tx := &mempool.Tx{ID: fmt.Sprint("reward-", nonce), Sender: chain.MiningRewardFunderAddress, Recipient: escrow,
			Amount: amount, Nonce: nonce, ContractID: chain.MiningRewardContractID, Payload: pl}
		nonce++
		return tx
	}
	block(12, join)
	block(13, reward(3, 1))          // below the network-rewards height: the whole reward
	block(15, reward(4.56, 2))       // from it: the miner's share only
	block(16, reward(1.23456789, 3)) // an amount that is not a whole number of shares

	re := chain.NewPulseStateStore()
	if _, err := replayPulseStateFromBlocks(re, blocks); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if re.StateRoot() != live.StateRoot() {
		t.Fatalf("the PULSE state rebuilt from the blocks differs from the live one:\nreplay %+v\nlive   %+v",
			re.EscrowedProofs(string(pool.ID())), live.EscrowedProofs(string(pool.ID())))
	}
	// What the escrow records is what its account holds (to under a dust per reward).
	var dust uint64
	for _, e := range re.EscrowedProofs(string(pool.ID())) {
		dust += e.Dust
	}
	acc, _ := accounts.Get(escrow)
	if acc == nil || float64(dust)/float64(chain.DustPerCell) > acc.Balance+1e-12 || acc.Balance-float64(dust)/float64(chain.DustPerCell) > 3e-8 {
		t.Fatalf("escrow records %d dust, its account holds %v", dust, acc)
	}
}
