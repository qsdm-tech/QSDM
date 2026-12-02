package chain

import (
	"bufio"
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

const scheduleCell = 3.56490987 // the schedule's epoch-0 reward

func setIssuanceRuleForTest(t *testing.T, h uint64) {
	t.Helper()
	SetRC1120RulesHeight(h)
	t.Cleanup(func() { SetRC1120RulesHeight(0) })
}

func funderReward(nonce uint64, to string, amount float64) *mempool.Tx {
	return &mempool.Tx{ID: "reward-" + to, Sender: MiningRewardFunderAddress, Recipient: to,
		Amount: amount, Nonce: nonce, ContractID: MiningRewardContractID}
}

func funderHeartbeat(nonce uint64) *mempool.Tx {
	return &mempool.Tx{ID: "heartbeat", Sender: MiningRewardFunderAddress, Recipient: MiningRewardFunderAddress, Nonce: nonce}
}

func blockOf(h uint64, txs ...*mempool.Tx) *Block { return &Block{Height: h, Transactions: txs} }

// The rule's cases, on the pure function: amounts above the schedule and
// the cap are refused from the activation height, and accepted below it, as
// every node does today.
func TestIssuanceRule_Cases(t *testing.T) {
	setIssuanceRuleForTest(t, 10)
	cases := []struct {
		name string
		blk  *Block
		ok   bool
	}{
		{"heartbeat", blockOf(10, funderHeartbeat(0)), true},
		{"schedule exact", blockOf(10, funderReward(0, "m", scheduleCell)), true},
		// Live block 300,000: three float shares sum one ULP above the reward.
		{"live 300000 split", blockOf(10, funderReward(0, "a", 0.85132176), funderReward(1, "b", 1.6494359100000002),
			funderReward(2, "c", 1.0641522)), true},
		{"10,000x the schedule", blockOf(10, funderReward(0, "overpaid", 35649.0987)), false},
		{"cap + 1 CELL", blockOf(10, funderReward(0, "overpaid", 90_000_001)), false},
		{"two rewards of 5,000x", blockOf(10, funderReward(0, "a", 17824.54935), funderReward(1, "b", 17824.54935)), false},
		{"two halves of the schedule", blockOf(10, funderReward(0, "a", scheduleCell/2), funderReward(1, "b", scheduleCell/2)), true},
		{"one dust above", blockOf(10, funderReward(0, "m", scheduleCell+1e-8)), false},
		{"plain transfer from the funder", blockOf(10, &mempool.Tx{ID: "x", Sender: MiningRewardFunderAddress, Recipient: "overpaid", Amount: 1}), false},
		{"unknown contract from the funder", blockOf(10, &mempool.Tx{ID: "x", Sender: MiningRewardFunderAddress, Recipient: "overpaid", Amount: 1, ContractID: "qsdm/anything/v1"}), false},
		{"reward with a fee", blockOf(10, &mempool.Tx{ID: "x", Sender: MiningRewardFunderAddress, Recipient: "m", Amount: 1, Fee: 0.5, ContractID: MiningRewardContractID}), false},
		{"reward to the funder", blockOf(10, funderReward(0, MiningRewardFunderAddress, 1)), false},
		{"zero reward", blockOf(10, funderReward(0, "m", 0)), false},
		{"heartbeat with an amount", blockOf(10, &mempool.Tx{ID: "x", Sender: MiningRewardFunderAddress, Recipient: MiningRewardFunderAddress, Amount: 5}), false},
		{"other senders are not the rule's business", blockOf(10, &mempool.Tx{ID: "x", Sender: "alice", Recipient: "bob", Amount: 1e9}), true},
	}
	for _, c := range cases {
		err := CheckBlockIssuance(c.blk)
		if c.ok && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrIssuanceRule) {
			t.Errorf("%s: got %v, want ErrIssuanceRule", c.name, err)
		}
		// One block below the activation height the rule is inert.
		below := *c.blk
		below.Height = 9
		if err := CheckBlockIssuance(&below); err != nil {
			t.Errorf("%s: below the activation height: %v", c.name, err)
		}
	}
	SetRC1120RulesHeight(0)
	if err := CheckBlockIssuance(blockOf(10, funderReward(0, "overpaid", 90_000_001))); err != nil {
		t.Fatalf("rule off: %v", err)
	}
}

// The bound follows the reward schedule (EmissionSchedule.BlockRewardDust): at
// the first halving it halves with the reward. A PULSE escrow reward counts
// its gross amount like any reward.
func TestIssuanceRule_FollowsTheSchedule(t *testing.T) {
	setIssuanceRuleForTest(t, 1)
	halving := DefaultEmissionSchedule().NextHalvingHeight(0)
	after := ScheduledRewardCell(halving)
	if halving <= 1 || ScheduledRewardCell(halving-1) != scheduleCell || !(after > 0 && after < scheduleCell) {
		t.Fatalf("fixture: first halving at %d, reward %v before it and %v from it", halving, ScheduledRewardCell(halving-1), after)
	}
	escrow := PulseEscrowAddress(strings.Repeat("ab", 32), "member")
	for _, c := range []struct {
		h   uint64
		amt float64
		ok  bool
	}{
		{halving - 1, scheduleCell, true}, {halving - 1, scheduleCell + 1e-8, false},
		{halving, after, true}, {halving, after + 1e-8, false}, {halving, scheduleCell, false},
	} {
		err := CheckBlockIssuance(blockOf(c.h, funderReward(0, "m", c.amt)))
		if (err == nil) != c.ok {
			t.Errorf("h=%d amount %v: got %v, want ok=%v", c.h, c.amt, err, c.ok)
		}
	}
	half := scheduleCell / 2
	if err := CheckBlockIssuance(blockOf(10, funderReward(0, "m", half), funderReward(1, escrow, half))); err != nil {
		t.Fatalf("solo + pooled = the reward: %v", err)
	}
	if err := CheckBlockIssuance(blockOf(10, funderReward(0, "m", half), funderReward(1, escrow, half+0.01))); !errors.Is(err, ErrIssuanceRule) {
		t.Fatalf("solo + pooled above the reward: %v", err)
	}
}

// Every reward set the producer's driver builds passes: one reward split over
// 1..40 miners by proof count, with Tier-3 multipliers in [0, 1], at heights
// before and after the first halving (blockdriver buildTxsAt's formula).
func TestIssuanceRule_DriverSharesAlwaysPass(t *testing.T) {
	setIssuanceRuleForTest(t, 1)
	rng := rand.New(rand.NewSource(1121))
	halving := DefaultEmissionSchedule().NextHalvingHeight(0)
	for _, h := range []uint64{1_166_000, 1_210_000, 3_000_000, halving, 3 * halving} {
		rewardCell := ScheduledRewardCell(h)
		for trial := 0; trial < 3000; trial++ {
			n := 1 + rng.Intn(40)
			counts := make([]int, n)
			total := 0
			for i := range counts {
				counts[i] = 1 + rng.Intn(1024)
				total += counts[i]
			}
			var txs []*mempool.Tx
			for i, c := range counts {
				mult := 1.0
				if rng.Intn(4) == 0 {
					mult = rng.Float64()
				}
				share := rewardCell * float64(c) / float64(total) * mult
				if !(share > 0) {
					continue
				}
				txs = append(txs, funderReward(uint64(i), "m", share))
			}
			if err := CheckBlockIssuance(blockOf(h, txs...)); err != nil {
				t.Fatalf("h=%d trial %d (%d miners): %v", h, trial, n, err)
			}
		}
	}
}

// liveSample is one real block of the live chain reduced to its funder
// transactions (testdata/issuance_live_samples.ndjson: public API samples of
// 2026-11-22 between heights 100,000 and 1,166,611, every block that paid a
// reward plus every 64th, and the first blocks of the journal).
type liveSample struct {
	Height       uint64        `json:"height"`
	ProducerID   string        `json:"producer_id"`
	Transactions []*mempool.Tx `json:"transactions"`
}

func loadLiveSamples(t *testing.T) []liveSample {
	t.Helper()
	f, err := os.Open("testdata/issuance_live_samples.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []liveSample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var s liveSample
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// History: with the rule active from height 1, every sampled live block from
// the reward contract era passes. The genesis seed (height 0) and the early
// rewards the d7 driver sent as plain transfers (heights 7..106,697 on the
// live chain) break
// R1, which is why the rule needs an activation height and must not be
// switched on below 106,698 (R2 alone holds there too).
func TestIssuanceRule_LiveHistorySamples(t *testing.T) {
	setIssuanceRuleForTest(t, 1)
	samples := loadLiveSamples(t)
	if len(samples) < 300 {
		t.Fatalf("only %d samples", len(samples))
	}
	var passed, legacy, paid int
	maxRatio := 0.0
	for _, s := range samples {
		blk := &Block{Height: s.Height, Transactions: s.Transactions}
		var sum float64
		for _, tx := range s.Transactions {
			sum += tx.Amount
		}
		if s.Height > 0 && sum > 0 {
			paid++
			if r := sum / ScheduledRewardCell(s.Height); r > maxRatio {
				maxRatio = r
			}
			if !(sum <= ScheduledRewardCell(s.Height)*(1+IssuanceSumSlack)) {
				t.Errorf("height %d: R2 fails: %v", s.Height, sum)
			}
		}
		err := CheckBlockIssuance(blk)
		switch {
		case s.Height == 0:
			// The rule never binds height 0 (an activation height is >= 1);
			// the pinned genesis seed (100 CELL) would break R1 and R2.
			moved := &Block{Height: 1, Transactions: s.Transactions}
			if err != nil || !errors.Is(CheckBlockIssuance(moved), ErrIssuanceRule) {
				t.Errorf("genesis: at 0 %v; the seed at height 1 must be refused", err)
			}
		case s.Height <= 106_697 && sum > 0:
			// Early rewards (the d7 driver) were plain funder transfers.
			if !errors.Is(err, ErrIssuanceRule) || !strings.HasPrefix(s.Transactions[0].ID, "solo-reward-") {
				t.Errorf("height %d: legacy shape: %v", s.Height, err)
			}
			legacy++
		default:
			if err != nil {
				t.Errorf("height %d (producer %s): %v", s.Height, s.ProducerID, err)
			}
			passed++
		}
	}
	t.Logf("%d samples: %d pass, %d legacy-shape blocks below 106,698, %d paid blocks, max sum/schedule %.17g",
		len(samples), passed, legacy, paid, maxRatio)
	if maxRatio <= 1 {
		t.Fatal("the samples lost the one-ULP case the slack exists for")
	}
}

// issuanceNode is a node with the production applier shape (an
// EnrollmentAwareApplier over an AccountStore, as cmd/qsdm wires it) and a
// funder holding the canonical 1e15 CELL bookkeeping balance.
type issuanceNode struct {
	bp       *BlockProducer
	pool     *mempool.Mempool
	accounts *AccountStore
}

func newIssuanceNode(t *testing.T) *issuanceNode {
	t.Helper()
	accounts := NewAccountStore()
	accounts.Credit(MiningRewardFunderAddress, 1e15)
	accounts.Credit("alice", 100)
	aware := NewEnrollmentAwareApplier(accounts, NewEnrollmentApplier(accounts, enrollment.NewInMemoryState()))
	pool := mempool.New(mempool.DefaultConfig())
	t.Cleanup(pool.Stop)
	bp := NewBlockProducer(pool, aware, DefaultProducerConfig())
	aware.SetHeightFn(func() uint64 {
		if !bp.HasTip() {
			return 0
		}
		return bp.TipHeight() + 1
	})
	return &issuanceNode{bp: bp, pool: pool, accounts: accounts}
}

func (n *issuanceNode) produce(t *testing.T, txs ...*mempool.Tx) *Block {
	t.Helper()
	for _, tx := range txs {
		tx.AddedAt = time.Now()
		if err := n.pool.Add(tx); err != nil {
			t.Fatalf("pool add %s: %v", tx.ID, err)
		}
	}
	blk, err := n.bp.ProduceBlock()
	if err != nil {
		t.Fatalf("ProduceBlock: %v", err)
	}
	return blk
}

func balanceOf(a *AccountStore, addr string) float64 {
	if acc, ok := a.Get(addr); ok {
		return acc.Balance
	}
	return 0
}

// End to end: a producer that skips the rule seals a block paying 90,000,001
// CELL. A follower that pins that producer (so the block is authorized)
// accepts it without the rule and refuses it with the rule; its tip and
// balances do not move.
func TestIssuanceRule_FollowerRefusesOverScheduleBlock(t *testing.T) {
	build := func() []*Block {
		SetRC1120RulesHeight(0) // a producer with the rule removed
		p := newIssuanceNode(t)
		// The follower pins this producer, and a pinned producer must sign
		// its blocks (externalProducerAllowlist.checkBlock).
		signer, _ := newBFTKey(t)
		p.bp.SetBlockSigner(signer)
		b0 := p.produce(t, funderHeartbeat(0))
		b1 := p.produce(t, funderReward(1, "overpaid", 90_000_001))
		return []*Block{b0, b1}
	}
	for _, withRule := range []bool{false, true} {
		blocks := build()
		f := newIssuanceNode(t)
		f.bp.SetAuthorizedBlockProducers([]string{blocks[0].ProducerID})
		if withRule {
			setIssuanceRuleForTest(t, 1)
		}
		if err := f.bp.TryAppendExternalBlock(blocks[0]); err != nil {
			t.Fatalf("genesis: %v", err)
		}
		err := f.bp.TryAppendExternalBlock(blocks[1])
		got := balanceOf(f.accounts, "overpaid")
		if !withRule {
			if err != nil || got != 90_000_001 || f.bp.TipHeight() != 1 {
				t.Fatalf("without the rule: err %v, overpaid %v, tip %d", err, got, f.bp.TipHeight())
			}
			continue
		}
		if !errors.Is(err, ErrIssuanceRule) {
			t.Fatalf("with the rule: got %v, want ErrIssuanceRule", err)
		}
		if got != 0 || f.bp.TipHeight() != 0 || balanceOf(f.accounts, MiningRewardFunderAddress) != 1e15 {
			t.Fatalf("refused block changed state: overpaid %v, tip %d", got, f.bp.TipHeight())
		}
		SetRC1120RulesHeight(0)
	}
}

// A schedule-sized reward from the same producer is accepted with the rule.
func TestIssuanceRule_FollowerAcceptsScheduledReward(t *testing.T) {
	setIssuanceRuleForTest(t, 1)
	p := newIssuanceNode(t)
	blocks := []*Block{p.produce(t, funderHeartbeat(0)), p.produce(t, funderReward(1, "miner", scheduleCell))}
	f := newIssuanceNode(t)
	for _, b := range blocks {
		if err := f.bp.TryAppendExternalBlock(b); err != nil {
			t.Fatalf("height %d: %v", b.Height, err)
		}
	}
	if got := balanceOf(f.accounts, "miner"); got != scheduleCell {
		t.Fatalf("miner %v", got)
	}
}

// The producer drops a funder transaction the rule refuses (TxFailed), so it
// never seals a block its followers refuse; other transactions still seal. The
// other transaction is a signed wallet transfer: from the same height the
// transaction rules refuse a plain one (tx_rules.go, R0).
func TestIssuanceRule_ProducerDropsOverScheduleReward(t *testing.T) {
	setIssuanceRuleForTest(t, 1)
	p := newIssuanceNode(t)
	env, transfer := signedWalletTransfer(t)
	p.accounts.Credit(env.Sender, 10)
	p.produce(t, funderHeartbeat(0))
	blk := p.produce(t, funderReward(1, "overpaid", 90_000_001), transfer)
	if len(blk.Transactions) != 1 || blk.Transactions[0].ID != transfer.ID {
		t.Fatalf("block 1 holds %d txs", len(blk.Transactions))
	}
	if balanceOf(p.accounts, "overpaid") != 0 {
		t.Fatal("the producer paid the over-schedule reward")
	}
	if err := CheckBlockIssuance(blk); err != nil {
		t.Fatal(err)
	}
}

// One block's check costs a pass over its transactions and one schedule
// lookup.
func BenchmarkCheckBlockIssuance(b *testing.B) {
	SetRC1120RulesHeight(1)
	defer SetRC1120RulesHeight(0)
	for _, h := range []uint64{1_166_000, 1_300_000} {
		share := ScheduledRewardCell(h) / 5
		var txs []*mempool.Tx
		for i := 0; i < 5; i++ {
			txs = append(txs, funderReward(uint64(i), "m", share))
		}
		for i := 0; i < 95; i++ {
			txs = append(txs, &mempool.Tx{ID: "u", Sender: "alice", Recipient: "bob", Amount: 1})
		}
		blk := blockOf(h, txs...)
		name := "h1166000"
		if h >= 1_210_000 {
			name = "h1300000"
		}
		b.Run(name+"-100tx", func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if err := CheckBlockIssuance(blk); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// From the network-rewards height the bound is 4.56 CELL; a PULSE escrow
// reward counts its gross amount like any reward.
func TestIssuanceRule_FollowsTheNetworkRewardsSchedule(t *testing.T) {
	setNetworkRewardsForTest(t, 100)
	setIssuanceRuleForTest(t, 50)
	escrow := PulseEscrowAddress(strings.Repeat("ab", 32), "member")
	for _, c := range []struct {
		h   uint64
		amt float64
		ok  bool
	}{
		{99, scheduleCell, true}, {99, 4.56, false},
		{100, 4.56, true}, {100, 4.56 + 1e-8, false}, {5_000_000, 4.56, true},
	} {
		err := CheckBlockIssuance(blockOf(c.h, funderReward(0, "m", c.amt)))
		if (err == nil) != c.ok {
			t.Errorf("h=%d amount %v: got %v, want ok=%v", c.h, c.amt, err, c.ok)
		}
	}
	if err := CheckBlockIssuance(blockOf(100, funderReward(0, "m", 2.28), funderReward(1, escrow, 2.28))); err != nil {
		t.Fatalf("solo + pooled = 4.56: %v", err)
	}
	if err := CheckBlockIssuance(blockOf(100, funderReward(0, "m", 2.28), funderReward(1, escrow, 2.29))); !errors.Is(err, ErrIssuanceRule) {
		t.Fatalf("solo + pooled above 4.56: %v", err)
	}
}
