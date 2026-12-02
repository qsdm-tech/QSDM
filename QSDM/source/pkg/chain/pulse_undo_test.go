package chain

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/pulse"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// The PULSE apply path no longer copies the whole PULSE store and account store per transaction (pulse_undo.go).
// These tests run the old code (the previous release, copied below as the reference) and the new code side by side on random
// transaction sequences and require the same error, accounts, PULSE state and state roots after every step.

// legacyPulseApply is the previous release's PulseStateStore.apply, unchanged apart from its name and the calls to the copies
// of reclaim and settle below.
func legacyPulseApply(s *PulseStateStore, tx *mempool.Tx, accounts *AccountStore, h uint64) error {
	if !PulseActiveAt(h) {
		return ErrPulseInactive
	}
	a, err := DecodePulseTx(tx)
	if err != nil {
		return err
	}
	snapshot := s.ChainReplayClone().(*PulseStateStore)
	var accSnap *AccountStore
	if accounts != nil {
		accSnap = accounts.Clone()
		if err := accounts.ChargeAndBumpNonceAllowCreate(tx.Sender, tx.Fee, tx.Nonce); err != nil {
			return err
		}
	}
	fail := func(err error) error {
		_ = s.RestoreFromChainReplay(snapshot)
		if accounts != nil {
			accounts.RestoreFrom(accSnap)
		}
		return err
	}
	switch a.Op {
	case "join":
		if _, ok := pulsePool(a.Pool); !ok {
			return fail(ErrPulseUnknown)
		}
		s.mu.Lock()
		s.members[tx.Sender] = a.Pool
		s.stats.Joins++
		s.mu.Unlock()
	case "leave":
		s.mu.Lock()
		if _, ok := s.members[tx.Sender]; !ok {
			s.mu.Unlock()
			return fail(ErrPulseNotMember)
		}
		delete(s.members, tx.Sender)
		s.stats.Leaves++
		s.mu.Unlock()
	case "reclaim":
		if err := legacyPulseReclaim(s, tx.Sender, a.Proofs, accounts, h); err != nil {
			return fail(err)
		}
	case "settle":
		if err := legacyPulseSettle(s, tx.Sender, a, accounts, h); err != nil {
			return fail(err)
		}
	}
	return nil
}

// legacyPulseReclaim is the previous release's PulseStateStore.reclaim.
func legacyPulseReclaim(s *PulseStateStore, owner string, proofs []string, accounts *AccountStore, h uint64) error {
	p := PulseParamsSnapshot()
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[string]bool{}
	type move struct {
		from string
		dust uint64
	}
	var moves []move
	for _, id := range proofs {
		e, ok := s.escrow[id]
		if !ok || seen[id] || e.Owner != owner {
			return ErrPulseMismatch
		}
		seen[id] = true
		if h < e.Height || h-e.Height < p.ReclaimAfterBlocks {
			return ErrPulseNotDue
		}
		moves = append(moves, move{PulseEscrowAddress(e.Pool, e.Owner), e.Dust})
	}
	if accounts != nil {
		for _, m := range moves {
			if err := pulseMove(accounts, m.from, owner, m.dust); err != nil {
				return err
			}
		}
	}
	for _, id := range proofs {
		delete(s.escrow, id)
		s.used[id] = true
	}
	s.stats.Reclaims++
	return nil
}

// legacyPulseSettle is the previous release's PulseStateStore.settle.
func legacyPulseSettle(s *PulseStateStore, sender string, a PulseAction, accounts *AccountStore, h uint64) error {
	params := PulseParamsSnapshot()
	body, err := hex.DecodeString(a.Batch)
	if err != nil {
		return ErrPulseBadTx
	}
	sig, err := hex.DecodeString(a.BatchSig)
	if err != nil {
		return ErrPulseBadTx
	}
	b, err := pulse.DecodeBatch(body)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPulseBadTx, err)
	}
	if string(b.PoolID) != sender {
		return fmt.Errorf("%w: the settle sender is not the batch's pool", ErrPulseMismatch)
	}
	e, ok := pulsePool(sender)
	if !ok {
		return ErrPulseUnknown
	}
	pkb, _ := hex.DecodeString(e.PublicKey)
	pk, err := pulse.ParsePublicKey(pkb)
	if err != nil || !pulse.Verify(pk, pulse.BatchDomain, body, sig) {
		return ErrPulseSignature
	}
	maxFee := params.MaxFeeBPS
	if e.MaxFeeBPS != 0 && e.MaxFeeBPS < maxFee {
		maxFee = e.MaxFeeBPS
	}
	if b.FeeBPS > maxFee {
		return fmt.Errorf("%w: fee %d bps above the ceiling %d", ErrPulseMismatch, b.FeeBPS, maxFee)
	}
	if b.Height > h || b.Height < params.ActivationHeight {
		return fmt.Errorf("%w: batch height %d outside %d..%d", ErrPulseMismatch, b.Height, params.ActivationHeight, h)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.Seq <= s.seq[sender] {
		return ErrPulseReplay
	}
	weightOwners := map[string]bool{}
	for _, w := range b.Weights {
		if s.members[string(w.Owner)] != sender {
			return fmt.Errorf("%w: weight owner %s is not a member of this pool", ErrPulseMismatch, w.Owner)
		}
		weightOwners[string(w.Owner)] = true
	}
	var pooled uint64
	type move struct {
		from string
		dust uint64
	}
	var moves []move
	for _, id := range b.ProofIDs {
		if s.used[id] {
			return ErrPulseReplay
		}
		pe, ok := s.escrow[id]
		if !ok || pe.Pool != sender || pe.Height > b.Height {
			return fmt.Errorf("%w: proof %s is not escrowed for this pool by height %d", ErrPulseMismatch, id, b.Height)
		}
		if !weightOwners[pe.Owner] {
			return fmt.Errorf("%w: proof %s belongs to %s, who has no weight in the batch", ErrPulseMismatch, id, pe.Owner)
		}
		if pooled+pe.Dust < pooled {
			return errors.New("pulse: pooled amount overflows")
		}
		pooled += pe.Dust
		moves = append(moves, move{PulseEscrowAddress(pe.Pool, pe.Owner), pe.Dust})
	}
	epoch := h / pulseEpochBlocks
	paid := s.paid[epoch]
	in := pulse.SplitInput{Pooled: pooled, FeeBPS: b.FeeBPS, FeeTo: b.FeeTo, FloorDust: b.FloorDust,
		Weights: b.Weights, Owed: map[pulse.Address]uint64{},
		CapLeft: func(a pulse.Address) uint64 {
			used := paid[string(a)]
			if used >= params.PayeeEpochCapDust {
				return 0
			}
			return params.PayeeEpochCapDust - used
		}}
	for k, v := range s.owed[sender] {
		in.Owed[pulse.Address(k)] = v
	}
	res, err := pulse.Split(in)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPulseMismatch, err)
	}
	if !pulse.Conserved(in, res) {
		return errors.New("pulse: split does not conserve value")
	}
	if accounts != nil {
		carry := pulseCarry(sender)
		for _, m := range moves {
			if err := pulseMove(accounts, m.from, carry, m.dust); err != nil {
				return fmt.Errorf("pulse: escrow %s: %w", m.from, err)
			}
		}
		for _, p := range res.Payouts {
			if err := pulseMove(accounts, carry, string(p.To), p.Amount); err != nil {
				return fmt.Errorf("pulse: carry account: %w", err)
			}
		}
	}
	for _, id := range b.ProofIDs {
		delete(s.escrow, id)
		s.used[id] = true
	}
	s.seq[sender] = b.Seq
	owed := map[string]uint64{}
	for k, v := range res.Owed {
		owed[string(k)] = v
	}
	s.owed[sender] = owed
	if s.paid[epoch] == nil {
		s.paid[epoch] = map[string]uint64{}
	}
	for _, p := range res.Payouts {
		s.paid[epoch][string(p.To)] += p.Amount
		s.stats.PaidDust += p.Amount
	}
	for e := range s.paid {
		if e < epoch {
			delete(s.paid, e)
		}
	}
	s.stats.Settlements++
	s.stats.FeeDust += res.Fee
	s.stats.DustToFee += res.Dust
	return nil
}

// pulseWorld is one copy of the state the differential test drives.
type pulseWorld struct {
	accounts *AccountStore // nil: historical replay (PULSE state only)
	ps       *PulseStateStore
	legacy   bool
}

func (w *pulseWorld) apply(tx *mempool.Tx, h uint64) error {
	if w.legacy {
		return legacyPulseApply(w.ps, tx, w.accounts, h)
	}
	if w.accounts == nil {
		return w.ps.ApplyHistoricalTx(tx, h)
	}
	return w.ps.ApplyEconomicTx(tx, w.accounts, h)
}

// sameWorlds fails unless the two copies hold exactly the same state.
func sameWorlds(t *testing.T, step string, a, b *pulseWorld) {
	t.Helper()
	if a.ps.StateRoot() != b.ps.StateRoot() {
		t.Fatalf("%s: PULSE state root differs", step)
	}
	if a.ps.Stats() != b.ps.Stats() {
		t.Fatalf("%s: PULSE stats differ: %+v vs %+v", step, a.ps.Stats(), b.ps.Stats())
	}
	for name, pair := range map[string][2]any{
		"members": {a.ps.members, b.ps.members}, "escrow": {a.ps.escrow, b.ps.escrow}, "used": {a.ps.used, b.ps.used},
		"seq": {a.ps.seq, b.ps.seq}, "owed": {a.ps.owed, b.ps.owed}, "paid": {a.ps.paid, b.ps.paid},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatalf("%s: PULSE %s differ", step, name)
		}
	}
	if a.accounts == nil {
		return
	}
	if a.accounts.StateRoot() != b.accounts.StateRoot() {
		t.Fatalf("%s: account state root differs", step)
	}
	if !reflect.DeepEqual(a.accounts.AllAccounts(), b.accounts.AllAccounts()) {
		t.Fatalf("%s: accounts differ", step)
	}
}

// pulseDiffStats counts what the random sequences exercised, so the test can require coverage.
type pulseDiffStats struct {
	ok, failed map[string]int
	midMove    int // reclaim / settle failures after some CELL already moved
	afterFee   int // ops that failed after the sender was charged
	samples    map[string]map[string]bool
}

func (c *pulseDiffStats) sample(op, msg string) {
	if c.samples[op] == nil {
		c.samples[op] = map[string]bool{}
	}
	if len(msg) > 70 {
		msg = msg[:70]
	}
	if len(c.samples[op]) < 6 {
		c.samples[op][msg] = true
	}
}

func runPulseDifferential(t *testing.T, seed int64, steps int, cov *pulseDiffStats) {
	rng := rand.New(rand.NewSource(seed))
	t.Cleanup(func() { pulseParams.Store(nil) })
	poolA, _ := pulse.NewKeyPair()
	poolB, _ := pulse.NewKeyPair()
	stranger, _ := pulse.NewKeyPair() // a valid address that is no authorized pool
	feeTo, _ := pulse.NewKeyPair()
	capDust := uint64(1) << 60
	if rng.Intn(2) == 0 {
		capDust = balanceToDust(1.5)
	}
	params := PulseParams{ActivationHeight: 10, PayeeEpochCapDust: capDust, ReclaimAfterBlocks: 3,
		Pools: []pulse.PoolEntry{
			{ID: poolA.ID(), PublicKey: hex.EncodeToString(poolA.Pub.Bytes())},
			{ID: poolB.ID(), PublicKey: hex.EncodeToString(poolB.Pub.Bytes()), MaxFeeBPS: 100},
		}}
	if err := SetPulseParams(params); err != nil {
		t.Fatal(err)
	}
	pools := []*pulse.KeyPair{poolA, poolB}
	var members []*pulse.KeyPair
	for i := 0; i < 6; i++ {
		k, _ := pulse.NewKeyPair()
		members = append(members, k)
	}
	senders := append(append([]*pulse.KeyPair{}, members...), poolA, poolB)

	// The full pair applies every tx (with accounts); the replay pair (no accounts: ApplyHistoricalTx, the boot
	// rebuild) gets only what the full pair applied, as a node replaying blocks does.
	newW := &pulseWorld{accounts: NewAccountStore(), ps: NewPulseStateStore()}
	oldW := &pulseWorld{accounts: NewAccountStore(), ps: NewPulseStateStore(), legacy: true}
	newH := &pulseWorld{ps: NewPulseStateStore()}
	oldH := &pulseWorld{ps: NewPulseStateStore(), legacy: true}
	full := []*pulseWorld{oldW, newW}
	replay := []*pulseWorld{oldH, newH}
	for i, m := range members[:3] {
		for _, w := range full {
			w.accounts.Credit(string(m.ID()), float64(2+i)+0.123456789)
		}
	}
	for _, k := range pools { // the pools can pay a fee for their settle txs
		for _, w := range full {
			w.accounts.Credit(string(k.ID()), 1)
		}
	}

	h := uint64(20)
	proofN := 0
	signTx := func(k *pulse.KeyPair, a PulseAction, fee float64, nonce uint64) *mempool.Tx {
		payload, _ := json.Marshal(a)
		tx := &mempool.Tx{ID: fmt.Sprintf("s%d-%d", seed, rng.Int63()), Sender: string(k.ID()), Nonce: nonce, Fee: fee,
			ContractID: PulseContractID, Payload: payload, PublicKey: hex.EncodeToString(k.Pub.Bytes())}
		sig, err := k.Sign("", PulseTxSigningBytes(tx))
		if err != nil {
			t.Fatal(err)
		}
		tx.Signature = hex.EncodeToString(sig)
		return tx
	}
	nonceOf := func(addr string) uint64 {
		if acc, ok := oldW.accounts.Get(addr); ok {
			return acc.Nonce
		}
		return 0
	}
	feeAndNonce := func(addr string) (float64, uint64) {
		n := nonceOf(addr)
		fee := 0.0
		switch r := rng.Intn(20); {
		case r < 2:
			n += 1 + uint64(rng.Intn(2)) // a wrong nonce
		case r < 4:
			fee = 1000 // more than any balance here
		case r < 10:
			fee = 0.001
		}
		return fee, n
	}
	// chargeOK: the sender's charge succeeds, so a later failure of the op exercises the undo.
	chargeOK := func(tx *mempool.Tx) bool {
		acc, ok := oldW.accounts.Get(tx.Sender)
		if !ok {
			return tx.Fee == 0 && tx.Nonce == 0
		}
		return acc.Nonce == tx.Nonce && acc.Balance >= tx.Fee
	}
	moveErr := func(op, msg string) bool {
		switch op {
		case "settle":
			return strings.HasPrefix(msg, "pulse: escrow ") || strings.HasPrefix(msg, "pulse: carry account")
		case "reclaim":
			return strings.Contains(msg, "insufficient balance for") || strings.Contains(msg, " is empty") ||
				strings.Contains(msg, " not found")
		}
		return false
	}
	escrowedOf := func(pool string) []string {
		var ids []string
		for id := range oldW.ps.EscrowedProofs(pool) {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids
	}
	// sameReplay: the replay pair agrees with itself and holds the full pair's PULSE state.
	sameReplay := func(step string) {
		t.Helper()
		sameWorlds(t, "replay "+step, oldH, newH)
		if oldH.ps.StateRoot() != oldW.ps.StateRoot() {
			t.Fatalf("replay %s: the rebuilt PULSE state differs from the live one", step)
		}
	}
	pulseTxStep := func(op string, tx *mempool.Tx) {
		charged := chargeOK(tx)
		oldErr, newErr := errText(oldW.apply(tx, h)), errText(newW.apply(tx, h))
		if oldErr != newErr {
			t.Fatalf("%s at %d: old %q, new %q", op, h, oldErr, newErr)
		}
		step := fmt.Sprintf("%s at height %d (%s)", op, h, newErr)
		sameWorlds(t, step, oldW, newW)
		if newErr == "<nil>" {
			cov.ok[op]++
			for _, w := range replay {
				if err := w.apply(tx, h); err != nil {
					t.Fatalf("replay of an applied %s (legacy %v): %v", op, w.legacy, err)
				}
			}
			sameReplay(step)
			return
		}
		cov.failed[op]++
		cov.sample(op, newErr)
		if charged {
			cov.afterFee++
			if moveErr(op, newErr) {
				cov.midMove++
			}
		}
	}

	for i := 0; i < steps; i++ {
		switch r := rng.Intn(100); {
		case r < 22: // join: a known pool, sometimes an unknown one
			k := members[rng.Intn(len(members))]
			pool := string(pools[rng.Intn(2)].ID())
			if rng.Intn(8) == 0 {
				pool = string(stranger.ID())
			}
			fee, n := feeAndNonce(string(k.ID()))
			pulseTxStep("join", signTx(k, PulseAction{Op: "join", Pool: pool}, fee, n))
		case r < 30: // leave, often by a non-member
			k := members[rng.Intn(len(members))]
			fee, n := feeAndNonce(string(k.ID()))
			pulseTxStep("leave", signTx(k, PulseAction{Op: "leave"}, fee, n))
		case r < 50: // an escrowed reward (the producer's reward tx), to a member or not
			k := members[rng.Intn(len(members))]
			pool := string(pools[rng.Intn(2)].ID())
			if p, ok := oldW.ps.MemberPool(string(k.ID())); ok && rng.Intn(5) != 0 {
				pool = p
			}
			var ids []string
			for j := 0; j <= rng.Intn(3); j++ {
				proofN++
				ids = append(ids, fmt.Sprintf("p%d-%d", seed, proofN))
			}
			amount := float64(1+rng.Intn(300)) / 100
			tx := &mempool.Tx{ID: "r", Sender: MiningRewardFunderAddress, Recipient: PulseEscrowAddress(pool, string(k.ID())),
				Amount: amount, ContractID: MiningRewardContractID, Payload: lmp(ids...)}
			var errs []string
			for _, w := range full {
				err := w.ps.CheckEscrowReward(tx, h)
				if err == nil {
					w.accounts.Credit(tx.Recipient, tx.Amount)
					err = w.ps.RecordEscrow(tx, h)
				}
				errs = append(errs, errText(err))
			}
			if errs[0] != errs[1] {
				t.Fatalf("escrow reward: %q", errs)
			}
			sameWorlds(t, "escrow reward", oldW, newW)
			if errs[0] == "<nil>" {
				for _, w := range replay {
					if err := w.ps.RecordEscrow(tx, h); err != nil {
						t.Fatalf("replay escrow: %v", err)
					}
				}
				sameReplay("escrow reward")
			}
		case r < 72: // settle: escrowed proofs of one pool, weights over their owners and sometimes others
			pi := rng.Intn(2)
			pk := pools[pi]
			pool := string(pk.ID())
			ids := escrowedOf(pool)
			var pick []string
			for _, id := range ids {
				// Mostly proofs of current members, so most batches can settle.
				member := oldW.ps.members[oldW.ps.escrow[id].Owner] == pool
				if (member || rng.Intn(10) == 0) && rng.Intn(3) != 0 {
					pick = append(pick, id)
				}
			}
			if len(pick) == 0 || rng.Intn(12) == 0 {
				pick = append(pick, proofHex(fmt.Sprintf("bogus-%d", rng.Int63())))
			}
			owners := map[pulse.Address]bool{}
			for _, id := range pick {
				if e, ok := oldW.ps.escrow[id]; ok {
					owners[pulse.Address(e.Owner)] = true
				}
			}
			if len(owners) == 0 || rng.Intn(6) == 0 {
				owners[members[rng.Intn(len(members))].ID()] = true
			}
			var ownerList []string
			for o := range owners {
				ownerList = append(ownerList, string(o))
			}
			sort.Strings(ownerList)
			var ws []pulse.Weight
			for _, o := range ownerList {
				ws = append(ws, pulse.Weight{Owner: pulse.Address(o), Weight: uint64(1 + rng.Intn(9))})
			}
			pulse.SortWeights(ws)
			ceiling := []int{300, 100}[pi]
			feeBPS := rng.Intn(ceiling + 1)
			if rng.Intn(7) == 0 {
				feeBPS = ceiling + 1 + rng.Intn(50)
			}
			seq := oldW.ps.LastSeq(pool) + 1
			if rng.Intn(10) == 0 {
				seq--
			}
			bh := h
			if rng.Intn(12) == 0 {
				bh = h + 1
			}
			b := &pulse.Batch{Version: pulse.BatchVersion, PoolID: pk.ID(), Seq: seq, Height: bh,
				FeeBPS: uint16(feeBPS), FeeTo: feeTo.ID(), FloorDust: uint64(rng.Intn(3)) * 10_000_000,
				ProofIDs: pick, Weights: ws}
			sb, err := pulse.SignBatch(pk, b)
			if err != nil {
				t.Fatalf("SignBatch: %v", err)
			}
			sender := pk
			if rng.Intn(15) == 0 {
				sender = senders[rng.Intn(len(senders))]
			}
			fee, n := feeAndNonce(string(sender.ID()))
			pulseTxStep("settle", signTx(sender, PulseAction{Op: "settle", Batch: hex.EncodeToString(sb.Body),
				BatchSig: hex.EncodeToString(sb.Sig)}, fee, n))
		case r < 82: // reclaim: own proofs, due or not, sometimes someone else's or an unknown one
			k := members[rng.Intn(len(members))]
			var pick []string
			for _, pool := range pools {
				for _, id := range escrowedOf(string(pool.ID())) {
					if (oldW.ps.escrow[id].Owner == string(k.ID()) || rng.Intn(20) == 0) && rng.Intn(2) == 0 {
						pick = append(pick, id)
					}
				}
			}
			if len(pick) == 0 || rng.Intn(10) == 0 {
				pick = append(pick, proofHex(fmt.Sprintf("unknown-%d", rng.Int63())))
			}
			fee, n := feeAndNonce(string(k.ID()))
			pulseTxStep("reclaim", signTx(k, PulseAction{Op: "reclaim", Proofs: pick}, fee, n))
		case r < 90: // drain an escrow or carry account, so a later reclaim or settle fails half-way
			var addrs []string
			for _, acc := range oldW.accounts.AllAccounts() {
				if _, _, escrow := ParsePulseEscrow(acc.Address); escrow && acc.Balance > 0 {
					addrs = append(addrs, acc.Address)
				}
			}
			if len(addrs) == 0 {
				continue
			}
			addr := addrs[rng.Intn(len(addrs))]
			acc, _ := oldW.accounts.Get(addr)
			amt := acc.Balance
			if rng.Intn(2) == 0 {
				amt = acc.Balance / 2
			}
			for _, w := range full {
				if err := w.accounts.Debit(addr, amt); err != nil {
					t.Fatalf("drain: %v", err)
				}
			}
			sameWorlds(t, "drain", oldW, newW)
		default: // time passes; now and then a whole epoch
			h += uint64(1 + rng.Intn(4))
			if rng.Intn(15) == 0 {
				h += pulseEpochBlocks
			}
		}
	}
}

// The keys are fresh on every run (crypto/rand), so each run tries different sequences; the seed fixes only the
// mix of operations.
func TestPulseApplyMatchesWholeStoreCopy(t *testing.T) {
	cov := &pulseDiffStats{ok: map[string]int{}, failed: map[string]int{}, samples: map[string]map[string]bool{}}
	for seed := int64(1); seed <= 8; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { runPulseDifferential(t, seed, 350, cov) })
	}
	t.Logf("ok %v, failed %v, failed after CELL moved %d, failed after the fee %d", cov.ok, cov.failed, cov.midMove, cov.afterFee)
	for op, s := range cov.samples {
		t.Logf("%s failures, e.g.: %v", op, s)
	}
	// Floors well under what the runs reach (about 30-45 settles and 10-25 reclaims applied, 130 failures after
	// CELL moved), so the test cannot pass while skipping a path.
	for op, min := range map[string]int{"join": 50, "leave": 20, "settle": 5, "reclaim": 2} {
		if cov.ok[op] < min || cov.failed[op] < min {
			t.Fatalf("%s: %d applied, %d failed: the sequences must exercise both (at least %d each)", op, cov.ok[op],
				cov.failed[op], min)
		}
	}
	if cov.midMove < 10 || cov.afterFee < 50 {
		t.Fatalf("failures after CELL moved %d, after the fee %d: the undo paths went untested", cov.midMove, cov.afterFee)
	}
}

// A failed join to an unknown pool by a fresh key (fee 0, nonce 0) must not leave the account it created.
func TestPulseFailedJoinLeavesNoAccount(t *testing.T) {
	f := newPulseFix(t, activeParams())
	stranger, _ := pulse.NewKeyPair()
	n := f.accounts.Count()
	root := f.aware.StateRoot()
	if err := f.apply(f.pulseTx(f.m1, PulseAction{Op: "join", Pool: string(stranger.ID())})); !errors.Is(err, ErrPulseUnknown) {
		t.Fatalf("join to an unknown pool: %v", err)
	}
	if f.accounts.Count() != n || f.aware.StateRoot() != root {
		t.Fatal("a refused join left state behind")
	}
	if _, ok := f.accounts.Get(string(f.m1.ID())); ok {
		t.Fatal("a refused join left the sender's new account")
	}
}
