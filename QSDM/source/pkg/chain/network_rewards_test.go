package chain

import (
	"errors"
	"math"
	"math/big"
	"math/rand"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

var (
	nrOps      = strings.Repeat("a1", 32)
	nrPlay     = strings.Repeat("b2", 32)
	nrSecurity = strings.Repeat("c3", 32)
)

func setNetworkRewardsForTest(t *testing.T, height uint64) {
	t.Helper()
	if err := SetNetworkRewards(NetworkRewardsConfig{ActivationHeight: height,
		OpsFund: nrOps, PlayFund: nrPlay, SecurityFund: nrSecurity}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = SetNetworkRewards(NetworkRewardsConfig{}) })
}

func TestNetworkRewards_OffIsLegacy(t *testing.T) {
	_ = SetNetworkRewards(NetworkRewardsConfig{})
	s := DefaultEmissionSchedule()
	b := s.BlocksPerEpoch
	for _, h := range []uint64{0, 1, 2, 1_190_000, b - 1, b, b + 1, 3*b + 5, 70 * b} {
		if s.RewardDustAt(h) != s.BlockRewardDust(h) || s.CumulativeDustAt(h) != s.CumulativeEmittedDust(h) ||
			s.EpochAt(h) != s.EpochForHeight(h) || s.NextHalvingAt(h) != s.NextHalvingHeight(h) ||
			s.RemainingDustAt(h) != s.RemainingSupplyDust(h) || s.RewardCellAt(h) != s.BlockRewardCell(h) {
			t.Fatalf("height %d: the schedule changed with the rules off", h)
		}
	}
	if OwnerCapCountedCell(5, 1.25) != 1.25 || NetworkRewardsFingerprint() != "" {
		t.Fatal("cap counting or fingerprint changed with the rules off")
	}
}

func TestNetworkRewards_ActivationNeedsThreeFunds(t *testing.T) {
	t.Cleanup(func() { _ = SetNetworkRewards(NetworkRewardsConfig{}) })
	_ = SetNetworkRewards(NetworkRewardsConfig{})
	bad := []NetworkRewardsConfig{
		{ActivationHeight: 10, PlayFund: nrPlay, SecurityFund: nrSecurity},
		{ActivationHeight: 10, OpsFund: nrOps, SecurityFund: nrSecurity},
		{ActivationHeight: 10, OpsFund: nrOps, PlayFund: nrPlay},
		{ActivationHeight: 10, OpsFund: strings.ToUpper(nrOps), PlayFund: nrPlay, SecurityFund: nrSecurity},
		{ActivationHeight: 10, OpsFund: nrOps[:62], PlayFund: nrPlay, SecurityFund: nrSecurity},
		{ActivationHeight: 10, OpsFund: nrOps, PlayFund: nrOps, SecurityFund: nrSecurity},
		{ActivationHeight: 10, OpsFund: nrOps, PlayFund: nrPlay, SecurityFund: MiningRewardFunderAddress},
	}
	for i, c := range bad {
		if err := SetNetworkRewards(c); !errors.Is(err, ErrNetworkRewardsFunds) {
			t.Fatalf("case %d: got %v", i, err)
		}
		if NetworkRewardsHeight() != 0 {
			t.Fatalf("case %d: a refused activation took effect", i)
		}
	}
	setNetworkRewardsForTest(t, 10)
	if !NetworkRewardsActiveAt(10) || NetworkRewardsActiveAt(9) || len(NetworkRewardsFingerprint()) != 16 {
		t.Fatal("a valid activation did not take effect")
	}
	if err := SetNetworkRewards(NetworkRewardsConfig{ActivationHeight: 20}); err == nil || NetworkRewardsHeight() != 10 {
		t.Fatal("a refused change must keep the previous activation")
	}
}

func TestNetworkRewards_RewardFromActivation(t *testing.T) {
	const h0 = 1_190_000
	setNetworkRewardsForTest(t, h0)
	s := DefaultEmissionSchedule()
	if got := s.RewardDustAt(h0 - 1); got != 356_490_987 {
		t.Fatalf("reward below the height %d", got)
	}
	if got := s.RewardDustAt(h0); got != 456_000_000 || s.RewardCellAt(h0) != "4.56000000" {
		t.Fatalf("reward at the height %d", got)
	}
	if s.CumulativeDustAt(h0) != s.CumulativeEmittedDust(h0-1)+456_000_000 {
		t.Fatal("cumulative emission is not continuous at the height")
	}
	if s.NextHalvingAt(h0-5) != h0 || s.EpochAt(h0) != 0 {
		t.Fatal("halving or epoch near the height")
	}
}

// Full scale: every allocation epoch from the activation height emits exactly
// its allocation (what was left of it for the first), the reward halves at
// each exhaustion, and the total never passes the 90,000,000 CELL cap.
func TestNetworkRewards_FullScaleAllocationsExact(t *testing.T) {
	s := DefaultEmissionSchedule()
	b := s.BlocksPerEpoch
	for _, h0 := range []uint64{1, 1_190_000, b, b + 1, b + 2, 2*b + 17, 40_000_000} {
		setNetworkRewardsForTest(t, h0)
		var allocCum uint64
		var spans []allocationSpan
		s.allocationSpans(h0, NetworkRewardsBlockRewardDust, func(sp allocationSpan) bool {
			spans = append(spans, sp)
			return true
		})
		e := uint32(0)
		for i, sp := range spans {
			for ; e <= sp.epoch; e++ {
				allocCum += s.EpochAllocationDust(e)
			}
			if sp.rate == 0 {
				if i != len(spans)-1 {
					t.Fatalf("h0 %d: a zero-rate span before the end", h0)
				}
				break
			}
			end := sp.start + sp.blocks() - 1
			if got := s.CumulativeDustAt(end); got != allocCum {
				t.Fatalf("h0 %d epoch %d: emitted %d at its last block, allocation %d", h0, sp.epoch, got, allocCum)
			}
			if sp.full > 0 && s.RewardDustAt(sp.start) != sp.rate {
				t.Fatalf("h0 %d epoch %d: first reward %d, rate %d", h0, sp.epoch, s.RewardDustAt(sp.start), sp.rate)
			}
			if sp.rest > 0 && s.RewardDustAt(end) != sp.rest {
				t.Fatalf("h0 %d epoch %d: last block %d, rest %d", h0, sp.epoch, s.RewardDustAt(end), sp.rest)
			}
			if i > 0 && spans[i-1].rate > 0 && spans[i-1].full > 0 && sp.rate != spans[i-1].rate/2 {
				t.Fatalf("h0 %d epoch %d: rate %d after %d is not a halving", h0, sp.epoch, sp.rate, spans[i-1].rate)
			}
			if s.EpochAt(end) != sp.epoch || s.NextHalvingAt(sp.start) != end+1 {
				t.Fatalf("h0 %d epoch %d: epoch or next halving", h0, sp.epoch)
			}
		}
		if final := s.CumulativeDustAt(1 << 62); final > CellMiningCapDust || s.RewardDustAt(1<<62) != 0 {
			t.Fatalf("h0 %d: final emission %d, cap %d", h0, final, CellMiningCapDust)
		}
		if h0 == 1_190_000 {
			final := s.CumulativeDustAt(1 << 62)
			var at99 uint64
			for _, sp := range spans {
				if sp.rate > 0 && s.CumulativeDustAt(sp.start+sp.blocks()-1)*100 >= final*99 {
					at99 = sp.start + sp.blocks() - 1
					break
				}
			}
			t.Logf("h0 1,190,000: final supply %d dust (cap less %d dust); 99%% by height %d, about %.1f years after h0 at 10 s blocks",
				final, CellMiningCapDust-final, at99, float64(at99-h0)*10/31_557_600)
		}
	}
}

// Scaled brute force: every block from 1 to the end of emission, for several
// activation heights, against the closed form: never above the cap, and each
// epoch's allocation exactly.
func TestNetworkRewards_ScaledSupplySimulation(t *testing.T) {
	s, err := NewEmissionSchedule(9_000_000_000, 1_000, 1)
	if err != nil {
		t.Fatal(err)
	}
	const base = 6_000_000
	for _, h0 := range []uint64{1, 2, 500, 999, 1000, 1001, 1500, 2500} {
		var sum, lastReward uint64
		var allocCum uint64
		epochEnds := map[uint64]uint64{}
		s.allocationSpans(h0, base, func(sp allocationSpan) bool {
			if sp.rate > 0 {
				epochEnds[sp.start+sp.blocks()-1] = sp.emittedFrom + sp.total()
			}
			return true
		})
		for h := uint64(1); ; h++ {
			var r uint64
			if h < h0 {
				r = s.BlockRewardDust(h)
			} else {
				r = s.allocationRewardAt(h0, base, h)
				if h > h0 && r > lastReward && lastReward != 0 {
					// Only the partial last block of an epoch is smaller; the
					// next epoch's rate is never above the one before.
					if r > base {
						t.Fatalf("h0 %d height %d: reward %d above the base", h0, h, r)
					}
				}
			}
			sum += r
			if sum > s.MiningCapDust {
				t.Fatalf("h0 %d height %d: emitted %d above the cap", h0, h, sum)
			}
			if h >= h0 {
				if got := s.allocationCumulativeAt(h0, base, h); got != sum {
					t.Fatalf("h0 %d height %d: closed form %d, brute force %d", h0, h, got, sum)
				}
				if want, ok := epochEnds[h]; ok && want != sum {
					t.Fatalf("h0 %d height %d: epoch ends at %d, want %d", h0, h, sum, want)
				}
			}
			lastReward = r
			if h >= h0 && r == 0 {
				break
			}
		}
		for e := uint32(0); e < 63; e++ {
			allocCum += s.EpochAllocationDust(e)
		}
		if sum > allocCum || allocCum > s.MiningCapDust {
			t.Fatalf("h0 %d: emitted %d, allocations %d, cap %d", h0, sum, allocCum, s.MiningCapDust)
		}
	}
}

func TestNetworkRewards_SplitExactInDust(t *testing.T) {
	r := rand.New(rand.NewSource(1113))
	amounts := []uint64{0, 1, 9, 10, 99, 100, 9_999, 10_000, 10_001, 356_490_987, 456_000_000, CellMiningCapDust, math.MaxUint64}
	for i := 0; i < 200_000; i++ {
		amounts = append(amounts, r.Uint64()%(10*456_000_000)+1)
	}
	floorBps := func(a, bps uint64) uint64 {
		v := new(big.Int).Mul(new(big.Int).SetUint64(a), new(big.Int).SetUint64(bps))
		return v.Quo(v, big.NewInt(10_000)).Uint64()
	}
	var total, parts big.Int
	for _, a := range amounts {
		sp := SplitRewardDust(a, false)
		if sp.Ops != floorBps(a, 800) || sp.Play != floorBps(a, 500) || sp.Security != floorBps(a, 200) {
			t.Fatalf("amount %d: shares %+v", a, sp)
		}
		if sp.Miner+sp.Ops+sp.Play+sp.Security != a || sp.Miner < floorBps(a, 8500) {
			t.Fatalf("amount %d: parts %+v do not sum", a, sp)
		}
		full := SplitRewardDust(a, true)
		if full.Security != 0 || full.SecurityToMiner != sp.Security || full.Miner != sp.Miner+sp.Security ||
			full.Ops != sp.Ops || full.Play != sp.Play {
			t.Fatalf("amount %d: ceiling split %+v", a, full)
		}
		if a == math.MaxUint64 {
			continue
		}
		total.Add(&total, new(big.Int).SetUint64(a))
		for _, p := range []uint64{sp.Miner, sp.Ops, sp.Play, sp.Security} {
			parts.Add(&parts, new(big.Int).SetUint64(p))
		}
	}
	if total.Cmp(&parts) != 0 {
		t.Fatalf("drift: rewards %s, parts %s", total.String(), parts.String())
	}
}

func nrApplier(t *testing.T, height *uint64, state EnrollmentStateMutator) (*EnrollmentAwareApplier, *AccountStore) {
	t.Helper()
	accounts := NewAccountStore()
	accounts.Credit(MiningRewardFunderAddress, 1_000_000)
	if state == nil {
		state = enrollment.NewInMemoryState()
	}
	aware := NewEnrollmentAwareApplier(accounts, NewEnrollmentApplier(accounts, state))
	aware.SetHeightFn(func() uint64 { return *height })
	return aware, accounts
}

func nrBalance(a *AccountStore, addr string) float64 {
	if acc, ok := a.Get(addr); ok {
		return acc.Balance
	}
	return 0
}

func nrClose(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-8 {
		t.Fatalf("%s: %.10f, want %.10f", what, got, want)
	}
}

func TestNetworkRewards_ApplySplitBelowAndFromActivation(t *testing.T) {
	setNetworkRewardsForTest(t, 100)
	h := uint64(99)
	aware, acc := nrApplier(t, &h, nil)
	if err := aware.ApplyTx(protocolReward(0, 10)); err != nil {
		t.Fatal(err)
	}
	nrClose(t, "miner below", nrBalance(acc, "miner"), 10)
	nrClose(t, "ops below", nrBalance(acc, nrOps), 0)
	h = 100
	if err := aware.ApplyTx(protocolReward(1, 10)); err != nil {
		t.Fatal(err)
	}
	nrClose(t, "miner", nrBalance(acc, "miner"), 18.5)
	nrClose(t, "ops", nrBalance(acc, nrOps), 0.8)
	nrClose(t, "play", nrBalance(acc, nrPlay), 0.5)
	nrClose(t, "security", nrBalance(acc, nrSecurity), 0.2)
	nrClose(t, "funder", nrBalance(acc, MiningRewardFunderAddress), 1_000_000-20)
}

func TestNetworkRewards_SecurityCeiling(t *testing.T) {
	setNetworkRewardsForTest(t, 1)
	h := uint64(5)
	aware, acc := nrApplier(t, &h, nil)
	acc.Credit(nrSecurity, 99_999.99999999)
	if err := aware.ApplyTx(protocolReward(0, 10)); err != nil {
		t.Fatal(err)
	}
	nrClose(t, "security below the ceiling", nrBalance(acc, nrSecurity), 100_000.19999999)
	if err := aware.ApplyTx(protocolReward(1, 10)); err != nil {
		t.Fatal(err)
	}
	nrClose(t, "security at the ceiling", nrBalance(acc, nrSecurity), 100_000.19999999)
	nrClose(t, "miner", nrBalance(acc, "miner"), 8.5+8.7)
	if err := acc.Debit(nrSecurity, 50_000); err != nil {
		t.Fatal(err)
	}
	if err := aware.ApplyTx(protocolReward(2, 10)); err != nil {
		t.Fatal(err)
	}
	nrClose(t, "security after spending", nrBalance(acc, nrSecurity), 50_000.39999999)
	nrClose(t, "ops", nrBalance(acc, nrOps), 2.4)
}

// Deferred bonds fill from the miner's share only.
func TestNetworkRewards_BondFromMinerShare(t *testing.T) {
	aware, accounts, state := deferredRewardFixture(t)
	aware.SetHeightFn(func() uint64 { return enrollment.DeferredBondActivationHeight + 10 })
	setNetworkRewardsForTest(t, 1)
	if err := aware.ApplyTx(protocolReward(0, 4)); err != nil {
		t.Fatal(err)
	}
	rec, _ := state.Lookup("reward-rig")
	if rec.StakeDust != 340_000_000 {
		t.Fatalf("locked %d dust, want the miner's 85%% (340,000,000)", rec.StakeDust)
	}
	nrClose(t, "miner liquid", nrBalance(accounts, "miner"), 0)
	nrClose(t, "ops", nrBalance(accounts, nrOps), 0.32)
	nrClose(t, "play", nrBalance(accounts, nrPlay), 0.2)
	nrClose(t, "security", nrBalance(accounts, nrSecurity), 0.08)
	if mining.MinEnrollStakeDust <= 340_000_000 {
		t.Fatal("fixture assumption: the bond is not filled by one reward")
	}
}

func TestNetworkRewards_OwnerCapCountsMinerShare(t *testing.T) {
	setNetworkRewardsForTest(t, 100)
	if OwnerCapCountedCell(99, 10) != 10 {
		t.Fatal("below the height the whole reward counts")
	}
	nrClose(t, "from the height", OwnerCapCountedCell(100, 10), 8.5)
	nrClose(t, "a 4.56 reward", OwnerCapCountedCell(200, 4.56), 3.876)
}

// Blocks below the activation height replay exactly as with the rules off.
func TestNetworkRewards_ReplayBelowActivationUnchanged(t *testing.T) {
	run := func(on bool) string {
		if on {
			setNetworkRewardsForTest(t, 1000)
		} else {
			_ = SetNetworkRewards(NetworkRewardsConfig{})
		}
		h := uint64(0)
		aware, acc := nrApplier(t, &h, nil)
		for i := uint64(0); i < 50; i++ {
			h = i + 1
			tx := protocolReward(i, 0.123456789*float64(i+1))
			tx.Recipient = []string{"miner", "other", "third"}[i%3]
			if err := aware.ApplyTx(tx); err != nil {
				t.Fatal(err)
			}
		}
		return acc.StateRoot()
	}
	off, on := run(false), run(true)
	if off != on {
		t.Fatalf("state root below the height: off %s, scheduled %s", off, on)
	}
}

// At exactly 100,000 CELL the Security fund is full.
func TestNetworkRewards_SecurityCeilingBoundary(t *testing.T) {
	setNetworkRewardsForTest(t, 1)
	h := uint64(5)
	aware, acc := nrApplier(t, &h, nil)
	acc.Credit(nrSecurity, 100_000)
	if err := aware.ApplyTx(protocolReward(0, 10)); err != nil {
		t.Fatal(err)
	}
	nrClose(t, "security at exactly the ceiling", nrBalance(acc, nrSecurity), 100_000)
	nrClose(t, "miner", nrBalance(acc, "miner"), 8.7)
}
