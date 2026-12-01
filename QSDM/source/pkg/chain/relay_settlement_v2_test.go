package chain

// Relay settlement v2 on chain (relay_settlement_v2.go; the rc1120 rules).

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/edgepool"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

const (
	v2Contributor = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	v2Mother      = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	v2H           = 1000 // the rc1120 rules height in these tests
)

// v2Settler is a Relay with a fixed ML-DSA-87 key (fill byte) that signs
// deterministically, so its proofs and the state they leave never change.
type v2Settler struct {
	priv       *mldsa87.PrivateKey
	pub, relay string
	now        time.Time
}

func newV2Settler(t *testing.T, fill byte) *v2Settler {
	t.Helper()
	var seed [mldsa87.SeedSize]byte
	for i := range seed {
		seed[i] = fill
	}
	pk, sk := mldsa87.NewKeyFromSeed(&seed)
	raw, err := pk.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	pub := hex.EncodeToString(raw)
	relay, err := edgepool.SettlementRelayID(pub)
	if err != nil {
		t.Fatal(err)
	}
	return &v2Settler{priv: sk, pub: pub, relay: relay, now: time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)}
}

func (s *v2Settler) sign(t *testing.T, p edgepool.PoolProof, id func(edgepool.PoolProof) (string, error),
	canonical func(edgepool.PoolProof) ([]byte, error)) edgepool.PoolProof {
	t.Helper()
	var err error
	if p.ProofID, err = id(p); err != nil {
		t.Fatal(err)
	}
	msg, err := canonical(p)
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(s.priv, msg, nil, false, sig); err != nil {
		t.Fatal(err)
	}
	p.RelaySignature = hex.EncodeToString(sig)
	return p
}

func (s *v2Settler) base(ids []string, units uint64, root string) edgepool.PoolProof {
	return edgepool.PoolProof{
		Version: edgepool.ProtocolVersion, CoordinatorID: s.relay, Resource: edgepool.ResourceCPU,
		WindowStart: s.now.Add(-time.Minute).Format(time.RFC3339Nano), WindowEnd: s.now.Format(time.RFC3339Nano),
		WorkerCount: 1, JobCount: len(ids), TotalUnits: units, ReceiptRoot: root, ReceiptIDs: ids,
		SettlementVersion: edgepool.SettlementProtocolVersion, ContributorWallet: v2Contributor,
		MotherHiveWallet: v2Mother, EcosystemWallet: edgepool.ProductionEcosystemWallet, RelayPublicKey: s.pub,
	}
}

// v1 is a v1 proof as the Relay signs today (the golden fixture's).
func (s *v2Settler) v1(t *testing.T) edgepool.PoolProof {
	t.Helper()
	p := s.base([]string{strings.Repeat("1", 64), strings.Repeat("2", 64)}, 200, strings.Repeat("f", 64))
	return s.sign(t, p, edgepool.SettlementProofID, edgepool.SettlementProofCanonicalBytes)
}

// v2 is a v2 proof over receipts settling (task, round, slot) and paying
// reward split 70/15/15; attach puts the receipts in it; edit changes it
// before the Relay signs.
func (s *v2Settler) v2(t *testing.T, receipts []edgepool.SettlementReceipt, attach bool, task string, round, slot uint64,
	reward float64, edit func(p *edgepool.PoolProof)) edgepool.PoolProof {
	t.Helper()
	ids := make([]string, len(receipts))
	var units, memory uint64
	for i, r := range receipts {
		ids[i] = r.ReceiptID
		units += r.Units
		memory += r.MemoryMiB
	}
	p := s.base(ids, units, edgepool.SettlementReceiptRootV2(receipts))
	p.TotalMemoryMiB = memory
	p.SettlementVersion = edgepool.SettlementProtocolVersionV2
	p.TaskID, p.Round, p.Slot = task, round, slot
	p.RewardDust = balanceToDust(reward)
	p.ContributorDust, p.MotherHiveDust, p.EcosystemDust = pooledSettlementSplitDust(p.RewardDust)
	if attach {
		p.Receipts = append([]edgepool.SettlementReceipt(nil), receipts...)
	}
	if edit != nil {
		edit(&p)
	}
	return s.sign(t, p, edgepool.SettlementProofIDV2, edgepool.SettlementProofCanonicalBytesV2)
}

func v2SettlementReceipts(n int) []edgepool.SettlementReceipt {
	out := make([]edgepool.SettlementReceipt, n)
	for i := range out {
		d := sha256.Sum256([]byte(fmt.Sprintf("work-%d", i)))
		out[i] = edgepool.SettlementReceipt{ReceiptID: fmt.Sprintf("%064x", i+1), Digest: hex.EncodeToString(d[:]),
			Units: uint64(100 * (i + 1)), MemoryMiB: uint64(8 * i)}
	}
	return out
}

// store is the resource task authorizing this Relay, the Mother Hive staked
// and the reward pool funded; accounts hold the Mother Hive's 1 CELL.
func (s *v2Settler) store(t *testing.T) (*TaskStateStore, *AccountStore) {
	t.Helper()
	store := NewTaskStateStore()
	registerPooledTask(t, store, "qsdm-edge-worker", s.relay, s.now)
	if err := store.ApplyActions([]TaskAction{
		{ID: "stake", Sender: v2Mother, TaskID: "qsdm-edge-worker", Action: "stake", Amount: 1, Timestamp: s.now.Format(time.RFC3339Nano)},
		{ID: "fund", Sender: "sponsor", TaskID: "qsdm-edge-worker", Action: "fund", Amount: 1, Timestamp: s.now.Format(time.RFC3339Nano)},
	}); err != nil {
		t.Fatal(err)
	}
	accounts := NewAccountStore()
	accounts.Credit(v2Mother, 1)
	return store, accounts
}

// settle submits proof for (round, slot) paying reward at height h (the
// Mother Hive's first action).
func (s *v2Settler) settle(t *testing.T, store *TaskStateStore, accounts *AccountStore, proof edgepool.PoolProof,
	round, slot uint64, reward float64, h uint64) error {
	t.Helper()
	return store.ApplyEconomicTxAtHeight(pooledSubmitTx(t, "settle-1", 0, round, slot, proof, reward, s.now.Add(time.Second)), accounts, h)
}

func v2Balance(a *AccountStore, addr string) float64 {
	if acc, ok := a.Get(addr); ok {
		return acc.Balance
	}
	return 0
}

// paid reports whether the store and accounts show the 0.05 settlement paid
// (70/15/15), or nothing paid.
func v2Paid(t *testing.T, store *TaskStateStore, accounts *AccountStore) bool {
	t.Helper()
	c, m, e := v2Balance(accounts, v2Contributor), v2Balance(accounts, v2Mother), v2Balance(accounts, edgepool.ProductionEcosystemWallet)
	state, _ := store.GetTask("qsdm-edge-worker")
	switch {
	case mathAbs(c-0.035) < taskAmountEpsilon && mathAbs(m-1.0075) < taskAmountEpsilon && mathAbs(e-0.0075) < taskAmountEpsilon &&
		mathAbs(state.TotalRewardPaidAmount-0.05) < taskAmountEpsilon:
		return true
	case c == 0 && m == 1 && e == 0 && state.TotalRewardPaidAmount == 0:
		return false
	}
	t.Fatalf("balances %v/%v/%v, paid %v: neither the settlement nor nothing", c, m, e, state.TotalRewardPaidAmount)
	return false
}

// From the height a v1 proof is refused and nothing is paid; a v2 proof
// settles and pays exactly what its Relay signed. Below the height a v1 proof
// settles as before.
func TestRelaySettlementV2_V1RefusedFromTheHeight(t *testing.T) {
	setRC1120ForTest(t, v2H)
	s := newV2Settler(t, 0x31)
	store, accounts := s.store(t)
	if err := s.settle(t, store, accounts, s.v1(t), 2, 120, 0.05, 121); err != nil || !v2Paid(t, store, accounts) {
		t.Fatalf("v1 below the height: %v", err)
	}
	store, accounts = s.store(t)
	if err := s.settle(t, store, accounts, s.v1(t), 16, 1000, 0.05, v2H+1); !errors.Is(err, ErrRelaySettlementV1Refused) || v2Paid(t, store, accounts) {
		t.Fatalf("v1 at the height: %v", err)
	}
	proof := s.v2(t, v2SettlementReceipts(2), false, "qsdm-edge-worker", 16, 1000, 0.05, nil)
	if err := s.settle(t, store, accounts, proof, 16, 1000, 0.05, v2H+1); err != nil || !v2Paid(t, store, accounts) {
		t.Fatalf("v2 at the height: %v", err)
	}
	state, _ := store.GetTask("qsdm-edge-worker")
	if sub := state.Submissions["16"][v2Mother]; !sub.Claimed || sub.SettlementProofID != proof.ProofID {
		t.Fatalf("settlement record %+v", sub)
	}
}

// The chain refuses a settlement that would pay what its Relay did not sign,
// or for another task round: the payload's reward, this chain's split of it,
// the task, the round and the slot are bound. A change after signing fails
// the signature. Nothing is paid.
func TestRelaySettlementV2_RefusesWhatTheRelayDidNotSign(t *testing.T) {
	setRC1120ForTest(t, v2H)
	s := newV2Settler(t, 0x32)
	receipts := v2SettlementReceipts(1)
	for _, c := range []struct {
		name  string
		proof func() edgepool.PoolProof
		want  string // the refusal names what does not match
	}{
		{"the payload pays more than the Relay signed", func() edgepool.PoolProof {
			return s.v2(t, receipts, false, "qsdm-edge-worker", 16, 1000, 0.04, nil)
		}, "the payload pays 5000000 dust, the Relay signed 4000000"},
		{"the payload pays less than the Relay signed", func() edgepool.PoolProof {
			return s.v2(t, receipts, false, "qsdm-edge-worker", 16, 1000, 0.05, func(p *edgepool.PoolProof) {
				p.RewardDust, p.ContributorDust = 6_000_000, 4_500_000
			})
		}, "the payload pays 5000000 dust, the Relay signed 6000000"},
		{"shares that are not this chain's split", func() edgepool.PoolProof {
			return s.v2(t, receipts, false, "qsdm-edge-worker", 16, 1000, 0.05, func(p *edgepool.PoolProof) {
				p.ContributorDust, p.MotherHiveDust, p.EcosystemDust = 3_000_000, 1_000_000, 1_000_000
			})
		}, "the Relay signed the shares 3000000/1000000/1000000"},
		{"another task", func() edgepool.PoolProof {
			return s.v2(t, receipts, false, "qsdm-edge-worker-ram", 16, 1000, 0.05, nil)
		}, `signed for task "qsdm-edge-worker-ram"`},
		{"another round", func() edgepool.PoolProof {
			return s.v2(t, receipts, false, "qsdm-edge-worker", 15, 1000, 0.05, nil)
		}, "round 15 slot 1000, submitted"},
		{"another slot", func() edgepool.PoolProof {
			return s.v2(t, receipts, false, "qsdm-edge-worker", 16, 999, 0.05, nil)
		}, "round 16 slot 999, submitted"},
		{"changed after signing", func() edgepool.PoolProof {
			p := s.v2(t, receipts, false, "qsdm-edge-worker", 16, 1000, 0.04, nil)
			p.RewardDust, p.ContributorDust, p.MotherHiveDust, p.EcosystemDust = 5_000_000, 3_500_000, 750_000, 750_000
			return p
		}, "verify Relay settlement proof"},
	} {
		store, accounts := s.store(t)
		err := s.settle(t, store, accounts, c.proof(), 16, 1000, 0.05, v2H+1)
		signed := c.want != "verify Relay settlement proof"
		if err == nil || !strings.Contains(err.Error(), c.want) || signed != errors.Is(err, ErrRelaySettlementNotSigned) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if v2Paid(t, store, accounts) {
			t.Fatalf("%s: paid", c.name)
		}
	}
}

// Where the receipts travel with the proof the chain recomputes the root, the
// count and the totals; a root unrelated to the receipts is refused. Without them the root stays the authorized Relay's claim.
func TestRelaySettlementV2_ChainRecomputesTheReceiptRoot(t *testing.T) {
	setRC1120ForTest(t, v2H)
	s := newV2Settler(t, 0x33)
	receipts := v2SettlementReceipts(3)
	wrong := sha256.Sum256([]byte("completely unrelated content"))
	for _, c := range []struct {
		name   string
		attach bool
		edit   func(p *edgepool.PoolProof)
		pays   bool
	}{
		{"its receipts", true, nil, true},
		{"a root unrelated to its receipts", true, func(p *edgepool.PoolProof) { p.ReceiptRoot = hex.EncodeToString(wrong[:]) }, false},
		{"more units than its receipts hold", true, func(p *edgepool.PoolProof) { p.TotalUnits++ }, false},
		{"more memory than its receipts hold", true, func(p *edgepool.PoolProof) { p.TotalMemoryMiB++ }, false},
		{"a receipt more than its job count", true, func(p *edgepool.PoolProof) {
			p.Receipts = append(p.Receipts, edgepool.SettlementReceipt{ReceiptID: strings.Repeat("f", 64), Digest: strings.Repeat("0", 64)})
		}, false},
		{"an unrelated root without its receipts (the Relay's claim)", false, func(p *edgepool.PoolProof) { p.ReceiptRoot = hex.EncodeToString(wrong[:]) }, true},
	} {
		store, accounts := s.store(t)
		err := s.settle(t, store, accounts, s.v2(t, receipts, c.attach, "qsdm-edge-worker", 16, 1000, 0.05, c.edit), 16, 1000, 0.05, v2H+1)
		if c.pays != (err == nil) || !c.pays && !errors.Is(err, edgepool.ErrSettlementReceiptsMismatch) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if v2Paid(t, store, accounts) != c.pays {
			t.Fatalf("%s: paid %v", c.name, !c.pays)
		}
	}
}

// Below the height, with it unset or set: the v1 settlement leaves exactly the
// state the code before settlement v2 left (goldens taken from the tree before
// this change), and a v2 proof is refused with the same error as then.
func TestRelaySettlementV2_BelowTheHeightAsBefore(t *testing.T) {
	const (
		goldenTasks    = "a2ba017ed78a4189d80c81342217a0f6f04d5a7ced2b3c180e7d54e0ad22c24e"
		goldenAccounts = "269db2fdc6546aa01912ddc878f1e02b2df38602c19cac55094185a35dc085c5"
		goldenProofID  = "b9bd408cb02f56f0977abe508205f545b8ac052c6363b1e3152db56d0c74e724"
		goldenV2Error  = `chain: verify Relay settlement proof: settlement proof version must be "qsdm-edge-settlement/v1"`
	)
	for _, h := range []uint64{0, v2H} {
		setRC1120ForTest(t, h)
		s := newV2Settler(t, 0x5e)
		v1 := s.v1(t)
		if v1.ProofID != goldenProofID {
			t.Fatalf("the golden fixture changed: proof %s", v1.ProofID)
		}
		store, accounts := s.store(t)
		if err := s.settle(t, store, accounts, v1, 2, 120, 0.05, 121); err != nil {
			t.Fatal(err)
		}
		if store.StateRoot() != goldenTasks || accounts.StateRoot() != goldenAccounts {
			t.Fatalf("height %d: roots %s / %s after the v1 settlement, before the change %s / %s", h,
				store.StateRoot(), accounts.StateRoot(), goldenTasks, goldenAccounts)
		}
		relabeled := v1
		relabeled.SettlementVersion = edgepool.SettlementProtocolVersionV2
		for _, p := range []edgepool.PoolProof{s.v2(t, v2SettlementReceipts(2), true, "qsdm-edge-worker", 2, 120, 0.05, nil), relabeled} {
			err := store.ApplyEconomicTxAtHeight(pooledSubmitTx(t, "settle-2", 1, 2, 120, p, 0.05, s.now.Add(2*time.Second)), accounts, 121)
			if err == nil || err.Error() != goldenV2Error {
				t.Fatalf("height %d: a v2 proof below the height: %v", h, err)
			}
		}
		if store.StateRoot() != goldenTasks || accounts.StateRoot() != goldenAccounts {
			t.Fatalf("height %d: a refused v2 proof changed the state", h)
		}
	}
}
