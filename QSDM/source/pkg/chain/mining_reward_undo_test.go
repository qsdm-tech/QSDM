package chain

// rc1120 T2: a mining reward no longer copies the whole enrollment registry to
// undo a failure (mining_reward.go). These tests run the old code (rc1119,
// copied below as the reference) and the new code side by side on random
// reward sequences and require the same error, the same credited amount, the
// same accounts and enrollment records and the same state roots after every
// step; and they time both.

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/pulse"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// legacyApplyMiningRewardRC1119 is rc1119's EnrollmentApplier.applyMiningReward
// (hl2-rc1119 3700d36, mining_reward.go:47-100), unchanged apart from its name:
// it copies the whole registry before the accrual and restores the copy on
// every failure after it.
func legacyApplyMiningRewardRC1119(a *EnrollmentApplier, tx *mempool.Tx, height uint64, atHeight bool) (float64, error) {
	if a == nil || a.Accounts == nil || a.State == nil {
		return 0, errors.New("chain: mining reward enrollment state is not wired")
	}
	if tx == nil {
		return 0, errors.New("chain: nil mining reward tx")
	}
	if tx.ContractID != MiningRewardContractID || tx.Sender != MiningRewardFunderAddress {
		return 0, fmt.Errorf("chain: invalid mining reward contract or sender")
	}
	if tx.Fee != 0 || tx.Amount <= 0 || tx.Recipient == "" {
		return 0, fmt.Errorf("chain: invalid mining reward shape")
	}

	cloneable, ok := a.State.(enrollment.CloneableState)
	if !ok {
		return 0, errors.New("chain: mining reward requires cloneable enrollment state")
	}
	before := cloneable.Clone()
	rewardDust := balanceToDust(tx.Amount)
	bondOwner := tx.Recipient
	_, member, escrow := ParsePulseEscrow(tx.Recipient)
	if escrow {
		bondOwner = member
	}
	if atHeight && NetworkRewardsActiveAt(height) {
		return legacyApplySplitRewardRC1119(a, tx, height, cloneable, before, bondOwner, escrow)
	}
	lockedDust := a.State.AccrueBondFromReward(bondOwner, rewardDust)
	if lockedDust > rewardDust {
		_ = cloneable.Restore(before)
		return 0, errors.New("chain: enrollment locked more than the protocol reward")
	}
	if escrow && lockedDust > 0 {
		_ = cloneable.Restore(before)
		return 0, ErrPulseBondLocked
	}
	liquidAmount := tx.Amount - dustToBalance(lockedDust)
	if liquidAmount < 0 {
		liquidAmount = 0
	}
	if err := a.Accounts.ApplyProtocolReward(tx, liquidAmount); err != nil {
		if restoreErr := cloneable.Restore(before); restoreErr != nil {
			return 0, fmt.Errorf("chain: apply mining reward: %v (enrollment rollback failed: %w)", err, restoreErr)
		}
		return 0, fmt.Errorf("chain: apply mining reward: %w", err)
	}
	return liquidAmount, nil
}

// legacyApplySplitRewardRC1119 is rc1119's applySplitReward (mining_reward.go
// :107-150), unchanged apart from its name.
func legacyApplySplitRewardRC1119(a *EnrollmentApplier, tx *mempool.Tx, height uint64,
	cloneable enrollment.CloneableState, before enrollment.CloneableState, bondOwner string, escrow bool) (float64, error) {
	cfg, _ := NetworkRewards()
	var securityDust uint64
	if acc, ok := a.Accounts.Get(cfg.SecurityFund); ok && acc != nil {
		securityDust = balanceToDust(acc.Balance)
	}
	split, cfg, _ := rewardSplitFor(height, rewardDustOf(tx.Amount), securityDust)
	lockedDust := a.State.AccrueBondFromReward(bondOwner, split.Miner)
	if lockedDust > split.Miner {
		_ = cloneable.Restore(before)
		return 0, errors.New("chain: enrollment locked more than the miner's share of the protocol reward")
	}
	if escrow && lockedDust > 0 {
		_ = cloneable.Restore(before)
		return 0, ErrPulseBondLocked
	}
	held := split.Ops + split.Play + split.Security + lockedDust
	credits := []ProtocolCredit{
		{Address: cfg.OpsFund, Amount: dustToBalance(split.Ops)},
		{Address: cfg.PlayFund, Amount: dustToBalance(split.Play)},
		{Address: cfg.SecurityFund, Amount: dustToBalance(split.Security)},
	}
	if escrow && split.SecurityToMiner > 0 {
		held += split.SecurityToMiner
		credits = append(credits, ProtocolCredit{Address: bondOwner, Amount: dustToBalance(split.SecurityToMiner)})
	}
	liquidAmount := tx.Amount - dustToBalance(held)
	if liquidAmount < 0 {
		liquidAmount = 0
	}
	if err := a.Accounts.ApplyProtocolRewardSplit(tx, liquidAmount, credits); err != nil {
		if restoreErr := cloneable.Restore(before); restoreErr != nil {
			return 0, fmt.Errorf("chain: apply mining reward: %v (enrollment rollback failed: %w)", err, restoreErr)
		}
		return 0, fmt.Errorf("chain: apply mining reward: %w", err)
	}
	return liquidAmount, nil
}

// rewardWorld is one copy of the state the differential test drives.
type rewardWorld struct {
	accounts *AccountStore
	state    *enrollment.InMemoryState
	ea       *EnrollmentApplier
	legacy   bool
}

func newRewardWorld(legacy bool) *rewardWorld {
	accounts := NewAccountStore()
	state := enrollment.NewInMemoryState()
	return &rewardWorld{accounts: accounts, state: state, ea: NewEnrollmentApplier(accounts, state), legacy: legacy}
}

// apply is applyMiningReward (mode 0: ApplyMiningRewardTx, never split; 1:
// ApplyMiningRewardTxAt; 2: ApplyMiningRewardTxAtCredited, both split from the
// network-rewards height). The two At forms are one call; mode 0 goes through
// the public wrapper so the wrapper is covered too.
func (w *rewardWorld) apply(tx *mempool.Tx, h uint64, mode int) (float64, error) {
	if w.legacy {
		return legacyApplyMiningRewardRC1119(w.ea, tx, h, mode != 0)
	}
	switch mode {
	case 0:
		err := w.ea.ApplyMiningRewardTx(tx)
		return math.NaN(), err
	case 1:
		err := w.ea.ApplyMiningRewardTxAt(tx, h)
		return math.NaN(), err
	}
	return w.ea.ApplyMiningRewardTxAtCredited(tx, h)
}

// sameRewardWorlds fails unless the two copies hold exactly the same state.
func sameRewardWorlds(t *testing.T, step string, a, b *rewardWorld, nodeIDs []string) {
	t.Helper()
	if a.accounts.StateRoot() != b.accounts.StateRoot() {
		t.Fatalf("%s: account state root differs", step)
	}
	if !reflect.DeepEqual(a.accounts.AllAccounts(), b.accounts.AllAccounts()) {
		t.Fatalf("%s: accounts differ", step)
	}
	if a.state.StateRoot() != b.state.StateRoot() {
		t.Fatalf("%s: enrollment state root differs", step)
	}
	if a.state.Count() != b.state.Count() || a.state.Stats() != b.state.Stats() {
		t.Fatalf("%s: enrollment counts differ", step)
	}
	for _, id := range nodeIDs {
		ra, _ := a.state.Lookup(id)
		rb, _ := b.state.Lookup(id)
		if !reflect.DeepEqual(ra, rb) {
			t.Fatalf("%s: record %s differs: %+v vs %+v", step, id, ra, rb)
		}
	}
}

func rewardRecords(state *enrollment.InMemoryState, nodeIDs []string) map[string]enrollment.EnrollmentRecord {
	out := make(map[string]enrollment.EnrollmentRecord, len(nodeIDs))
	for _, id := range nodeIDs {
		if rec, _ := state.Lookup(id); rec != nil {
			out[id] = *rec
		}
	}
	return out
}

// expectAccrual is the accrual rule written out independently of
// AccrueBondFromReward, so a change to the accrual itself (shared by the old
// and the new path) is caught too: the owner's active, not yet fully bonded
// mining-rewards records fill in node-ID order from dust; nothing else
// changes. It returns the records as they must be after a reward that applied.
func expectAccrual(before map[string]enrollment.EnrollmentRecord, owner string, dust uint64) map[string]enrollment.EnrollmentRecord {
	var ids []string
	for id, rec := range before {
		if rec.Active() && rec.Owner == owner && rec.NormalizedBondMode() == enrollment.BondModeMiningRewards && !rec.FullyBonded() {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	after := make(map[string]enrollment.EnrollmentRecord, len(before))
	for id, rec := range before {
		after[id] = rec
	}
	for _, id := range ids {
		if dust == 0 {
			break
		}
		rec := after[id]
		lock := rec.BondRemainingDust()
		if lock > dust {
			lock = dust
		}
		rec.StakeDust += lock
		dust -= lock
		after[id] = rec
	}
	return after
}

// rewardDiffStats counts what the random sequences exercised, so the test can
// require coverage of every undo path.
type rewardDiffStats struct {
	ok, failed     map[string]int
	filledThenFail int // the reward filled a bond, then the account step failed: the undo ran
	escrowRefused  int // ErrPulseBondLocked after a fill: the undo ran
	filledOK       int // the reward filled a bond and applied
	samples        map[string]bool
}

const (
	rwOps      = "0101010101010101010101010101010101010101010101010101010101010101"
	rwPlay     = "0202020202020202020202020202020202020202020202020202020202020202"
	rwSecurity = "0303030303030303030303030303030303030303030303030303030303030303"
)

func runRewardDifferential(t *testing.T, seed int64, steps int, cov *rewardDiffStats) {
	rng := rand.New(rand.NewSource(seed))
	prevNR, _ := NetworkRewards()
	t.Cleanup(func() { _ = SetNetworkRewards(prevNR) })
	nrHeight := uint64(0)
	if seed%4 != 0 { // most seeds cross the network-rewards height; every fourth never reaches one
		nrHeight = uint64(40 + rng.Intn(120))
	}
	if err := SetNetworkRewards(NetworkRewardsConfig{ActivationHeight: nrHeight, OpsFund: rwOps, PlayFund: rwPlay,
		SecurityFund: rwSecurity}); err != nil {
		t.Fatal(err)
	}

	oldW, newW := newRewardWorld(true), newRewardWorld(false)
	worlds := []*rewardWorld{oldW, newW}

	// Owners: plain addresses, and PULSE members whose escrow accounts receive
	// pooled rewards (the bond owner is then the member).
	var owners []string
	for i := 0; i < 5; i++ {
		owners = append(owners, fmt.Sprintf("%064x", 0xa0+i))
	}
	var pools, members []string
	for i := 0; i < 2; i++ {
		k, err := pulse.NewKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		pools = append(pools, string(k.ID()))
	}
	for i := 0; i < 3; i++ {
		k, err := pulse.NewKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, string(k.ID()))
	}
	everyone := append(append([]string{}, owners...), members...)

	var nodeIDs []string
	gpu := 0
	enroll := func(owner string) {
		gpu++
		rec := enrollment.EnrollmentRecord{
			// Random names, so an owner's records fill in a different lexical order each time.
			NodeID:  fmt.Sprintf("rig-%c%c-%03d", 'a'+rune(rng.Intn(26)), 'a'+rune(rng.Intn(26)), gpu),
			Owner:   owner,
			GPUUUID: fmt.Sprintf("GPU-%04d", gpu),
			HMACKey: []byte(strings.Repeat("k", 32)),
		}
		switch r := rng.Intn(10); {
		case r < 7:
			rec.BondMode = enrollment.BondModeMiningRewards
		case r < 9:
			rec.BondMode = enrollment.BondModeUpfront
		}
		rec.RequiredStakeDust = []uint64{0, mining.MinEnrollStakeDust, dustPerCELL, 3 * dustPerCELL / 10, 50 * dustPerCELL}[rng.Intn(5)]
		need := rec.RequiredBondDust()
		switch rng.Intn(3) {
		case 0:
			rec.StakeDust = 0
		case 1:
			rec.StakeDust = uint64(rng.Int63n(int64(need)))
		default:
			rec.StakeDust = need
		}
		if rng.Intn(10) == 0 {
			rec.RevokedAtHeight = uint64(1 + rng.Intn(5))
		}
		for _, w := range worlds {
			if err := w.state.ApplyEnroll(rec); err != nil {
				t.Fatalf("enroll: %v", err)
			}
		}
		nodeIDs = append(nodeIDs, rec.NodeID)
	}
	for _, o := range everyone {
		for n := rng.Intn(5); n > 0; n-- {
			enroll(o)
		}
	}
	funding := float64(50 + rng.Intn(400))
	for _, w := range worlds {
		w.accounts.Credit(MiningRewardFunderAddress, funding)
	}
	sameRewardWorlds(t, "setup", oldW, newW, nodeIDs)

	h := uint64(1)
	funderNonce := func() uint64 {
		acc, ok := oldW.accounts.Get(MiningRewardFunderAddress)
		if !ok {
			return 0
		}
		return acc.Nonce
	}
	amounts := []float64{0.00000001, 0.37, 1, 3, 4.56, 7.3, 20, 120}
	for i := 0; i < steps; i++ {
		step := fmt.Sprintf("seed %d step %d (h %d)", seed, i, h)
		switch r := rng.Intn(100); {
		case r < 62: // a reward
			var to, bondOwner string
			switch q := rng.Intn(10); {
			case q < 5:
				to = everyone[rng.Intn(len(everyone))]
				bondOwner = to
			case q < 9:
				bondOwner = members[rng.Intn(len(members))]
				to = PulseEscrowAddress(pools[rng.Intn(len(pools))], bondOwner)
			default:
				to = fmt.Sprintf("%064x", 0xf00+rng.Intn(4)) // no records at all
				bondOwner = to
			}
			amount := amounts[rng.Intn(len(amounts))]
			if rng.Intn(4) == 0 {
				amount = float64(1+rng.Intn(2000)) / 100
			}
			nonce := funderNonce()
			if rng.Intn(8) == 0 {
				nonce += uint64(1 + rng.Intn(3)) // a bad nonce: the account step fails after the accrual
			}
			tx := &mempool.Tx{ID: fmt.Sprintf("rw-%d-%d", seed, i), Sender: MiningRewardFunderAddress, Recipient: to,
				Amount: amount, Nonce: nonce, ContractID: MiningRewardContractID}
			mode := rng.Intn(3)
			owes := oldW.state.OwesDeferredBond(bondOwner)
			recordsBefore := rewardRecords(newW.state, nodeIDs)
			accrue := balanceToDust(tx.Amount)
			if mode != 0 && NetworkRewardsActiveAt(h) {
				var securityDust uint64
				if sec, ok := oldW.accounts.Get(rwSecurity); ok {
					securityDust = balanceToDust(sec.Balance)
				}
				accrue = SplitRewardDust(rewardDustOf(tx.Amount), securityDust >= SecurityFundCeilingDust).Miner
			}
			gotOld, errOld := oldW.apply(tx, h, mode)
			gotNew, errNew := newW.apply(tx, h, mode)
			if (errOld == nil) != (errNew == nil) || (errOld != nil && errOld.Error() != errNew.Error()) {
				t.Fatalf("%s: errors differ: old %v, new %v", step, errOld, errNew)
			}
			if errOld != nil && (errors.Is(errOld, ErrPulseBondLocked) != errors.Is(errNew, ErrPulseBondLocked)) {
				t.Fatalf("%s: error classes differ: old %v, new %v", step, errOld, errNew)
			}
			if mode == 2 && math.Float64bits(gotOld) != math.Float64bits(gotNew) {
				t.Fatalf("%s: credited %v (old) vs %v (new)", step, gotOld, gotNew)
			}
			sameRewardWorlds(t, step, oldW, newW, nodeIDs)
			want := recordsBefore // a refused reward changes no record
			if errNew == nil {
				want = expectAccrual(recordsBefore, bondOwner, accrue)
			}
			if got := rewardRecords(newW.state, nodeIDs); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: records differ from the accrual rule (err %v)", step, errNew)
			}
			kind := "reward"
			if NetworkRewardsActiveAt(h) && mode != 0 {
				kind = "split reward"
			}
			if errOld == nil {
				cov.ok[kind]++
				if owes {
					cov.filledOK++
				}
				continue
			}
			cov.failed[kind]++
			switch {
			case errors.Is(errOld, ErrPulseBondLocked):
				cov.escrowRefused++
			case owes && strings.HasPrefix(errOld.Error(), "chain: apply mining reward:"):
				cov.filledThenFail++
			}
			if len(cov.samples) < 12 {
				cov.samples[errOld.Error()] = true
			}
		case r < 68: // a malformed reward: refused before anything changes
			tx := &mempool.Tx{ID: fmt.Sprintf("bad-%d-%d", seed, i), Sender: MiningRewardFunderAddress,
				Recipient: everyone[rng.Intn(len(everyone))], Amount: 1, Nonce: funderNonce(), ContractID: MiningRewardContractID}
			switch rng.Intn(5) {
			case 0:
				tx.Fee = 0.1
			case 1:
				tx.Amount = -1
			case 2:
				tx.Recipient = ""
			case 3:
				tx.ContractID = WalletTransferContractID
			default:
				tx.Sender = owners[0]
			}
			mode := rng.Intn(3)
			_, errOld := oldW.apply(tx, h, mode)
			_, errNew := newW.apply(tx, h, mode)
			if errOld == nil || errNew == nil || errOld.Error() != errNew.Error() {
				t.Fatalf("%s: malformed reward: old %v, new %v", step, errOld, errNew)
			}
			sameRewardWorlds(t, step, oldW, newW, nodeIDs)
			cov.failed["malformed"]++
		case r < 76: // a new record (often a deferred one) for someone
			enroll(everyone[rng.Intn(len(everyone))])
		case r < 82: // the funder runs low, or is topped up
			// One draw for both worlds: they must change alike.
			acc, _ := oldW.accounts.Get(MiningRewardFunderAddress)
			drain := acc != nil && acc.Balance > 4 && rng.Intn(2) == 0
			var debit, credit float64
			if drain {
				debit = acc.Balance - float64(rng.Intn(3)) - 0.5
			} else {
				credit = float64(20 + rng.Intn(200))
			}
			for _, w := range worlds {
				if drain {
					if err := w.accounts.Debit(MiningRewardFunderAddress, debit); err != nil {
						t.Fatalf("%s: drain: %v", step, err)
					}
				} else {
					w.accounts.Credit(MiningRewardFunderAddress, credit)
				}
			}
			sameRewardWorlds(t, step, oldW, newW, nodeIDs)
		case r < 86: // a record is unenrolled
			if len(nodeIDs) == 0 {
				continue
			}
			id := nodeIDs[rng.Intn(len(nodeIDs))]
			errOld := oldW.state.ApplyUnenroll(id, h)
			errNew := newW.state.ApplyUnenroll(id, h)
			if (errOld == nil) != (errNew == nil) {
				t.Fatalf("%s: unenroll: old %v, new %v", step, errOld, errNew)
			}
		case r < 90: // the Security fund reaches its ceiling, or drops below it
			sec, _ := oldW.accounts.Get(rwSecurity)
			for _, w := range worlds {
				if sec != nil && balanceToDust(sec.Balance) >= SecurityFundCeilingDust {
					if err := w.accounts.Debit(rwSecurity, sec.Balance/2); err != nil {
						t.Fatalf("%s: security debit: %v", step, err)
					}
				} else {
					w.accounts.Credit(rwSecurity, float64(SecurityFundCeilingDust/dustPerCELL))
				}
			}
			sameRewardWorlds(t, step, oldW, newW, nodeIDs)
		default: // blocks pass
			h += uint64(1 + rng.Intn(12))
		}
	}
}

// The keys are fresh on every run (crypto/rand), so each run tries different
// escrow addresses; the seed fixes the mix of operations.
func TestMiningRewardUndoMatchesWholeRegistryCopy(t *testing.T) {
	cov := &rewardDiffStats{ok: map[string]int{}, failed: map[string]int{}, samples: map[string]bool{}}
	for seed := int64(1); seed <= 8; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { runRewardDifferential(t, seed, 600, cov) })
	}
	t.Logf("ok %v, failed %v; bond filled then applied %d, filled then the account step failed %d, escrow refused after a fill %d",
		cov.ok, cov.failed, cov.filledOK, cov.filledThenFail, cov.escrowRefused)
	t.Logf("failures, e.g.: %v", cov.samples)
	// Floors well under what the runs reach, so the test cannot pass while
	// skipping a path: both reward forms applied and refused, and each undo
	// (an account failure after a fill, an escrow refusal after a fill).
	for kind, min := range map[string]int{"reward": 100, "split reward": 40} {
		if cov.ok[kind] < min || cov.failed[kind] < min/4 {
			t.Fatalf("%s: %d applied, %d failed: the sequences must exercise both", kind, cov.ok[kind], cov.failed[kind])
		}
	}
	if cov.filledOK < 50 || cov.filledThenFail < 20 || cov.escrowRefused < 20 || cov.failed["malformed"] < 20 {
		t.Fatalf("filled+applied %d, filled+failed %d, escrow refused %d, malformed %d: an undo path went untested",
			cov.filledOK, cov.filledThenFail, cov.escrowRefused, cov.failed["malformed"])
	}
}

// benchRewardApplier is a registry of n fully bonded records (2 per owner) and
// one owner, "deferred-owner", with a deferred record that never fills (its
// target is out of reach), with a funder that never runs dry.
func benchRewardApplier(b *testing.B, n int) *EnrollmentApplier {
	b.Helper()
	accounts := NewAccountStore()
	accounts.Credit(MiningRewardFunderAddress, 1e15)
	state := enrollment.NewInMemoryState()
	key := []byte(strings.Repeat("k", 32))
	for i := 0; i < n; i++ {
		if err := state.ApplyEnroll(enrollment.EnrollmentRecord{
			NodeID: fmt.Sprintf("rig-%07d", i), Owner: fmt.Sprintf("%064x", i/2), GPUUUID: fmt.Sprintf("GPU-%07d", i),
			HMACKey: key, BondMode: enrollment.BondModeMiningRewards, RequiredStakeDust: mining.MinEnrollStakeDust,
			StakeDust: mining.MinEnrollStakeDust,
		}); err != nil {
			b.Fatal(err)
		}
	}
	if err := state.ApplyEnroll(enrollment.EnrollmentRecord{
		NodeID: "rig-deferred", Owner: "deferred-owner", GPUUUID: "GPU-deferred", HMACKey: key,
		BondMode: enrollment.BondModeMiningRewards, RequiredStakeDust: math.MaxUint64 / 2,
	}); err != nil {
		b.Fatal(err)
	}
	return NewEnrollmentApplier(accounts, state)
}

func benchMiningReward(b *testing.B, n int, recipient string, badNonce bool) {
	ea := benchRewardApplier(b, n)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		nonce := uint64(i)
		if badNonce {
			nonce = math.MaxUint64 // never the funder's: every reward fails after its accrual
		}
		err := ea.ApplyMiningRewardTx(&mempool.Tx{ID: "bench", Sender: MiningRewardFunderAddress, Recipient: recipient,
			Amount: 4.56, Nonce: nonce, ContractID: MiningRewardContractID})
		if (err != nil) != badNonce {
			b.Fatalf("reward %d: %v", i, err)
		}
	}
}

// A reward to a fully bonded miner (the common case), and one that fills a
// deferred bond and then fails (the undo), on registries of 1k and 10k records.
func BenchmarkMiningReward_Registry1k(b *testing.B) {
	benchMiningReward(b, 1_000, fmt.Sprintf("%064x", 7), false)
}
func BenchmarkMiningReward_Registry10k(b *testing.B) {
	benchMiningReward(b, 10_000, fmt.Sprintf("%064x", 7), false)
}
func BenchmarkMiningReward_Registry10kFillThenFail(b *testing.B) {
	benchMiningReward(b, 10_000, "deferred-owner", true)
}

// overLockState reports more locked than it was given, which
// enrollment.InMemoryState never does, so the two "locked more than the
// reward" refusals run: each must undo the accrual it made.
type overLockState struct{ *enrollment.InMemoryState }

func (s overLockState) AccrueBondFromRewardUndoable(owner string, dust uint64) (uint64, enrollment.BondAccrualUndo) {
	locked, undo := s.InMemoryState.AccrueBondFromRewardUndoable(owner, dust)
	return locked + dust + 1, undo
}

func deferredRewardState(t *testing.T) *enrollment.InMemoryState {
	t.Helper()
	state := enrollment.NewInMemoryState()
	for _, id := range []string{"rig-b", "rig-a"} {
		if err := state.ApplyEnroll(enrollment.EnrollmentRecord{
			NodeID: id, Owner: "miner", GPUUUID: "GPU-" + id, BondMode: enrollment.BondModeMiningRewards,
			RequiredStakeDust: 3 * dustPerCELL,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return state
}

func TestMiningRewardUndo_OverLockIsUndone(t *testing.T) {
	prevNR, _ := NetworkRewards()
	t.Cleanup(func() { _ = SetNetworkRewards(prevNR) })
	if err := SetNetworkRewards(NetworkRewardsConfig{ActivationHeight: 100, OpsFund: rwOps, PlayFund: rwPlay, SecurityFund: rwSecurity}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		apply func(*EnrollmentApplier, *mempool.Tx) error
		want  string
	}{
		{"reward", func(ea *EnrollmentApplier, tx *mempool.Tx) error { return ea.ApplyMiningRewardTx(tx) },
			"chain: enrollment locked more than the protocol reward"},
		{"split reward", func(ea *EnrollmentApplier, tx *mempool.Tx) error { return ea.ApplyMiningRewardTxAt(tx, 100) },
			"chain: enrollment locked more than the miner's share of the protocol reward"},
	} {
		state := deferredRewardState(t)
		accounts := NewAccountStore()
		accounts.Credit(MiningRewardFunderAddress, 100)
		ea := NewEnrollmentApplier(accounts, overLockState{state})
		roots := state.StateRoot() + "/" + accounts.StateRoot()
		err := c.apply(ea, &mempool.Tx{ID: "over", Sender: MiningRewardFunderAddress, Recipient: "miner", Amount: 4,
			ContractID: MiningRewardContractID})
		if err == nil || err.Error() != c.want {
			t.Fatalf("%s: %v, want %q", c.name, err, c.want)
		}
		if got := state.StateRoot() + "/" + accounts.StateRoot(); got != roots {
			t.Fatalf("%s: the refused reward left its accrual behind", c.name)
		}
		for _, id := range []string{"rig-a", "rig-b"} {
			if rec, _ := state.Lookup(id); rec.StakeDust != 0 {
				t.Fatalf("%s: %s kept %d dust", c.name, id, rec.StakeDust)
			}
		}
	}
}

// copyOnlyState is a cloneable state that cannot undo an accrual (the field
// hides the promoted method), so applyMiningReward copies it as before; it
// must reach the same results as the undo.
type copyOnlyState struct {
	*enrollment.InMemoryState
	AccrueBondFromRewardUndoable struct{}
}

func TestMiningRewardUndo_StateWithoutUndoIsCopied(t *testing.T) {
	if _, ok := any(copyOnlyState{}).(interface {
		AccrueBondFromRewardUndoable(string, uint64) (uint64, enrollment.BondAccrualUndo)
	}); ok {
		t.Fatal("copyOnlyState still has the undo method (the test is wrong)")
	}
	undoState, copyState := deferredRewardState(t), deferredRewardState(t)
	worlds := []struct {
		state    *enrollment.InMemoryState
		accounts *AccountStore
		ea       *EnrollmentApplier
	}{{state: undoState}, {state: copyState}}
	for i := range worlds {
		worlds[i].accounts = NewAccountStore()
		worlds[i].accounts.Credit(MiningRewardFunderAddress, 5)
	}
	worlds[0].ea = NewEnrollmentApplier(worlds[0].accounts, undoState)
	worlds[1].ea = NewEnrollmentApplier(worlds[1].accounts, copyOnlyState{InMemoryState: copyState})
	for i, step := range []struct {
		nonce  uint64
		amount float64
		fails  bool
	}{
		{0, 2, false},  // fills rig-a with 2
		{5, 2, true},   // bad nonce after filling rig-a's last 1 and rig-b's 1: undone
		{1, 2, false},  // fills rig-a's last 1 and rig-b's 1
		{2, 30, true},  // the funder cannot pay: undone
		{2, 2.5, true}, // the funder holds 1: undone
		{2, 1, false},
	} {
		tx := &mempool.Tx{ID: fmt.Sprintf("c-%d", i), Sender: MiningRewardFunderAddress, Recipient: "miner",
			Amount: step.amount, Nonce: step.nonce, ContractID: MiningRewardContractID}
		errUndo := worlds[0].ea.ApplyMiningRewardTx(tx)
		errCopy := worlds[1].ea.ApplyMiningRewardTx(tx)
		if (errUndo != nil) != step.fails || fmt.Sprint(errUndo) != fmt.Sprint(errCopy) {
			t.Fatalf("step %d: undo %v, copy %v (want failure %v)", i, errUndo, errCopy, step.fails)
		}
		if undoState.StateRoot() != copyState.StateRoot() ||
			worlds[0].accounts.StateRoot() != worlds[1].accounts.StateRoot() {
			t.Fatalf("step %d: the copy and the undo reached different states", i)
		}
	}
	if rec, _ := copyState.Lookup("rig-b"); rec.StakeDust != 2*dustPerCELL {
		t.Fatalf("rig-b holds %d dust, want 2 CELL", rec.StakeDust)
	}
}
