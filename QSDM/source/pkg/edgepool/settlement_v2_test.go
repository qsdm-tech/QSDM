package edgepool

// Settlement v2 (the rc1120 rules): the Relay signs the task, round, slot and
// amounts it pays, and the receipt root commits each receipt's units and
// memory, so the verifier recomputes the root wherever the receipts travel
// with the proof.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

type v2Relay struct {
	priv   *mldsa87.PrivateKey
	pub    string
	relay  string
	wallet [3]string // contributor, Mother Hive, ecosystem
}

func newV2Relay(t *testing.T) *v2Relay {
	t.Helper()
	pk, sk, err := mldsa87.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pk.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	pub := hex.EncodeToString(raw)
	id, err := SettlementRelayID(pub)
	if err != nil {
		t.Fatal(err)
	}
	return &v2Relay{priv: sk, pub: pub, relay: id,
		wallet: [3]string{strings.Repeat("a", 64), strings.Repeat("b", 64), ProductionEcosystemWallet}}
}

// v2Receipts are n receipts sorted by ID, each with its own units and memory.
func v2Receipts(n int) []SettlementReceipt {
	out := make([]SettlementReceipt, n)
	for i := range out {
		d := sha256.Sum256([]byte(fmt.Sprintf("digest-%d", i)))
		out[i] = SettlementReceipt{ReceiptID: fmt.Sprintf("%064x", i+1), Digest: hex.EncodeToString(d[:]),
			Units: uint64(100 * (i + 1)), MemoryMiB: uint64(16 * i)}
	}
	return out
}

// unsigned is a v2 proof over receipts (attached when attach), not signed.
func (r *v2Relay) unsigned(receipts []SettlementReceipt, attach bool) PoolProof {
	ids := make([]string, len(receipts))
	var units, memory uint64
	for i, rc := range receipts {
		ids[i] = rc.ReceiptID
		units += rc.Units
		memory += rc.MemoryMiB
	}
	now := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	p := PoolProof{
		Version: ProtocolVersion, CoordinatorID: r.relay, Resource: ResourceCPU,
		WindowStart: now.Add(-time.Minute).Format(time.RFC3339Nano), WindowEnd: now.Format(time.RFC3339Nano),
		WorkerCount: 1, JobCount: len(receipts), TotalUnits: units, TotalMemoryMiB: memory,
		ReceiptRoot: SettlementReceiptRootV2(receipts), ReceiptIDs: ids,
		SettlementVersion: SettlementProtocolVersionV2,
		ContributorWallet: r.wallet[0], MotherHiveWallet: r.wallet[1], EcosystemWallet: r.wallet[2],
		RelayPublicKey: r.pub,
		TaskID:         "qsdm-edge-worker", Round: 2, Slot: 120,
		RewardDust: 5_000_000, ContributorDust: 3_500_000, MotherHiveDust: 750_000, EcosystemDust: 750_000,
	}
	if attach {
		p.Receipts = append([]SettlementReceipt(nil), receipts...)
	}
	return p
}

// sign gives p its v2 proof ID and the Relay's signature over it.
func (r *v2Relay) sign(t *testing.T, p PoolProof) PoolProof {
	t.Helper()
	var err error
	if p.ProofID, err = SettlementProofIDV2(p); err != nil {
		t.Fatal(err)
	}
	msg, err := SettlementProofCanonicalBytesV2(p)
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(r.priv, msg, nil, true, sig); err != nil {
		t.Fatal(err)
	}
	p.RelaySignature = hex.EncodeToString(sig)
	return p
}

// signV1 is the v1 signature of p (what the Relay signs today).
func (r *v2Relay) signV1(t *testing.T, p PoolProof) PoolProof {
	t.Helper()
	var err error
	if p.ProofID, err = SettlementProofID(p); err != nil {
		t.Fatal(err)
	}
	msg, err := SettlementProofCanonicalBytes(p)
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(r.priv, msg, nil, true, sig); err != nil {
		t.Fatal(err)
	}
	p.RelaySignature = hex.EncodeToString(sig)
	return p
}

func TestSettlementV2_SignedProofVerifies(t *testing.T) {
	r := newV2Relay(t)
	for _, attach := range []bool{false, true} {
		p := r.sign(t, r.unsigned(v2Receipts(3), attach))
		if err := VerifySettlementPoolProofV2(p); err != nil {
			t.Fatalf("receipts attached %v: %v", attach, err)
		}
	}
}

// A v2 proof whose signed root is unrelated to the
// receipts. Where the receipts travel with the proof the verifier recomputes
// the root and refuses it; without them the root stays the authorized Relay's
// claim, as the documentation says.
func TestSettlementV2_WrongRootRefusedWithTheReceipts(t *testing.T) {
	r := newV2Relay(t)
	receipts := v2Receipts(1)
	wrong := sha256.Sum256([]byte("completely unrelated content"))
	p := r.unsigned(receipts, true)
	p.ReceiptRoot = hex.EncodeToString(wrong[:])
	p = r.sign(t, p)
	if err := VerifySettlementPoolProofV2(p); !errors.Is(err, ErrSettlementReceiptsMismatch) {
		t.Fatalf("wrong root with its receipts: %v", err)
	}
	p.Receipts = nil
	if err := VerifySettlementPoolProofV2(p); err != nil {
		t.Fatalf("wrong root without receipts (the Relay's claim, not checkable): %v", err)
	}
}

// Attached receipts must reproduce what the Relay signed: the count, each ID
// in order, the unit and memory totals and the root (which commits each
// receipt's units, so units moved between receipts are caught too).
func TestSettlementV2_ReceiptsMustReproduceTheProof(t *testing.T) {
	r := newV2Relay(t)
	cases := []struct {
		name string
		edit func(p *PoolProof)
	}{
		{"total units", func(p *PoolProof) { p.TotalUnits++ }},
		{"total memory", func(p *PoolProof) { p.TotalMemoryMiB++ }},
		{"one receipt more", func(p *PoolProof) {
			p.Receipts = append(p.Receipts, SettlementReceipt{ReceiptID: strings.Repeat("f", 64), Digest: strings.Repeat("0", 64)})
		}},
		{"one receipt fewer", func(p *PoolProof) { p.Receipts = p.Receipts[:len(p.Receipts)-1] }},
		{"another receipt ID than the proof lists", func(p *PoolProof) {
			// The receipts reproduce the signed root, count and totals, but
			// name another receipt than receipt_ids does.
			p.Receipts[1].ReceiptID = strings.Repeat("0", 62) + "2f"
			p.ReceiptRoot = SettlementReceiptRootV2(p.Receipts)
		}},
		{"a digest", func(p *PoolProof) { p.Receipts[0].Digest = strings.Repeat("e", 64) }},
		{"units moved between receipts", func(p *PoolProof) { p.Receipts[0].Units += 50; p.Receipts[1].Units -= 50 }},
		{"memory moved between receipts", func(p *PoolProof) { p.Receipts[1].MemoryMiB += 8; p.Receipts[2].MemoryMiB -= 8 }},
		{"receipts out of order", func(p *PoolProof) { p.Receipts[0], p.Receipts[1] = p.Receipts[1], p.Receipts[0] }},
	}
	for _, c := range cases {
		p := r.unsigned(v2Receipts(3), true)
		c.edit(&p)
		p = r.sign(t, p) // the Relay signed exactly this proof: only the receipts can fail it
		if err := VerifySettlementPoolProofV2(p); !errors.Is(err, ErrSettlementReceiptsMismatch) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
}

// Every field v2 signs is bound: a change after signing is refused.
func TestSettlementV2_EverySignedFieldIsBound(t *testing.T) {
	r := newV2Relay(t)
	base := r.sign(t, r.unsigned(v2Receipts(2), false))
	for name, edit := range map[string]func(p *PoolProof){
		"task_id":          func(p *PoolProof) { p.TaskID = "qsdm-edge-worker-gpu" },
		"round":            func(p *PoolProof) { p.Round++ },
		"slot":             func(p *PoolProof) { p.Slot++ },
		"reward_dust":      func(p *PoolProof) { p.RewardDust += 3; p.ContributorDust += 3 },
		"contributor_dust": func(p *PoolProof) { p.ContributorDust++; p.EcosystemDust-- },
		"mother_hive_dust": func(p *PoolProof) { p.MotherHiveDust++; p.EcosystemDust-- },
		"ecosystem_dust":   func(p *PoolProof) { p.EcosystemDust++; p.ContributorDust-- },
		"total_units":      func(p *PoolProof) { p.TotalUnits++ },
		"receipt_root":     func(p *PoolProof) { p.ReceiptRoot = strings.Repeat("d", 64) },
		"contributor":      func(p *PoolProof) { p.ContributorWallet = strings.Repeat("c", 64) },
	} {
		p := base
		p.ReceiptIDs = append([]string(nil), base.ReceiptIDs...)
		edit(&p)
		if err := VerifySettlementPoolProofV2(p); err == nil {
			t.Fatalf("%s changed after signing: accepted", name)
		}
		// Signed as changed, it verifies: the refusal was the signature's.
		if err := VerifySettlementPoolProofV2(r.sign(t, p)); err != nil {
			t.Fatalf("%s re-signed: %v", name, err)
		}
	}
}

// A v2 signature never passes as v1 nor a v1 signature as v2; v1 and v2
// digests and proof IDs of the same contents differ, and v2 signs its own
// domain.
func TestSettlementV2_NeverPassesAsV1(t *testing.T) {
	r := newV2Relay(t)
	v2 := r.sign(t, r.unsigned(v2Receipts(2), false))
	asV1 := v2
	asV1.SettlementVersion = SettlementProtocolVersion
	if err := VerifySettlementPoolProof(asV1); err == nil {
		t.Fatal("a v2 signature passed the v1 verifier")
	}
	if err := VerifySettlementPoolProof(v2); err == nil {
		t.Fatal("the v1 verifier accepted a v2 proof")
	}
	v1 := r.unsigned(v2Receipts(2), false)
	v1.SettlementVersion = SettlementProtocolVersion
	v1.TaskID, v1.Round, v1.Slot = "", 0, 0
	v1.RewardDust, v1.ContributorDust, v1.MotherHiveDust, v1.EcosystemDust = 0, 0, 0, 0
	v1 = r.signV1(t, v1)
	if err := VerifySettlementPoolProof(v1); err != nil {
		t.Fatalf("v1 proof: %v", err)
	}
	asV2 := v1
	asV2.SettlementVersion = SettlementProtocolVersionV2
	if err := VerifySettlementPoolProofV2(asV2); err == nil {
		t.Fatal("a v1 signature passed the v2 verifier")
	}
	if err := VerifySettlementPoolProofV2(v1); err == nil {
		t.Fatal("the v2 verifier accepted a v1 proof")
	}
	saysV1 := r.unsigned(v2Receipts(2), false) // v2 fields, signed the v2 way, labelled v1
	saysV1.SettlementVersion = SettlementProtocolVersion
	if err := VerifySettlementPoolProofV2(r.sign(t, saysV1)); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("a v2-signed proof labelled v1: %v", err)
	}
	same := v2
	same.SettlementVersion = SettlementProtocolVersion
	id1, _ := SettlementProofID(same)
	id2, _ := SettlementProofIDV2(v2)
	b1, _ := SettlementProofCanonicalBytes(same)
	b2, _ := SettlementProofCanonicalBytesV2(v2)
	if id1 == id2 || bytes.Equal(b1, b2) {
		t.Fatal("v1 and v2 digests of the same contents are equal")
	}
	if !bytes.HasPrefix(b2, []byte(`{"domain":"qsdm-edge-settlement/v2"`)) || !bytes.HasPrefix(b1, []byte(`{"domain":"qsdm-edge-settlement/v1"`)) {
		t.Fatalf("signed domains: %.40s / %.40s", b1, b2)
	}
}

// A signed v2 proof is still refused when its shares do not add up to its
// reward, it pays nothing or names no task, or it fails any check v1 makes
// (the Relay identity, the wallets, the receipt IDs).
func TestSettlementV2_RefusesMalformedProofs(t *testing.T) {
	r := newV2Relay(t)
	for name, edit := range map[string]func(p *PoolProof){
		"the shares exceed the reward": func(p *PoolProof) { p.EcosystemDust++ },
		"the shares fall short":        func(p *PoolProof) { p.ContributorDust-- },
		"no reward":                    func(p *PoolProof) { p.RewardDust, p.ContributorDust, p.MotherHiveDust, p.EcosystemDust = 0, 0, 0, 0 },
		"shares that overflow to reward": func(p *PoolProof) {
			p.ContributorDust, p.MotherHiveDust, p.EcosystemDust = math.MaxUint64, 5_000_001, 0
		},
		"no task":                                func(p *PoolProof) { p.TaskID = "" },
		"a task ID with spaces":                  func(p *PoolProof) { p.TaskID = " qsdm-edge-worker" },
		"a coordinator not derived from the key": func(p *PoolProof) { p.CoordinatorID = "relay-friendly-name" },
		"an invalid payout wallet":               func(p *PoolProof) { p.ContributorWallet = "not-a-wallet" },
		"receipt IDs out of order":               func(p *PoolProof) { p.ReceiptIDs[0], p.ReceiptIDs[1] = p.ReceiptIDs[1], p.ReceiptIDs[0] },
		"a job count that is not the receipts'":  func(p *PoolProof) { p.JobCount = 3 },
	} {
		p := r.unsigned(v2Receipts(2), false)
		edit(&p)
		p = r.sign(t, p)
		if err := VerifySettlementPoolProofV2(p); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

// The v2 root commits each receipt's ID, digest, units and memory with every
// field length-prefixed, in the order given; it is never the v1 root.
func TestSettlementReceiptRootV2(t *testing.T) {
	receipts := v2Receipts(2)
	root := SettlementReceiptRootV2(receipts)
	if dec, err := hex.DecodeString(root); err != nil || len(dec) != sha256.Size {
		t.Fatalf("root %q", root)
	}
	for name, edit := range map[string]func(rs []SettlementReceipt){
		"units":  func(rs []SettlementReceipt) { rs[0].Units++ },
		"memory": func(rs []SettlementReceipt) { rs[1].MemoryMiB++ },
		"digest": func(rs []SettlementReceipt) { rs[0].Digest = strings.Repeat("1", 64) },
		"id":     func(rs []SettlementReceipt) { rs[1].ReceiptID = strings.Repeat("9", 64) },
		"order":  func(rs []SettlementReceipt) { rs[0], rs[1] = rs[1], rs[0] },
	} {
		changed := append([]SettlementReceipt(nil), receipts...)
		edit(changed)
		if SettlementReceiptRootV2(changed) == root {
			t.Fatalf("the root does not commit the %s", name)
		}
	}
	a := []SettlementReceipt{{ReceiptID: "ab", Digest: "c"}}
	b := []SettlementReceipt{{ReceiptID: "a", Digest: "bc"}}
	if SettlementReceiptRootV2(a) == SettlementReceiptRootV2(b) {
		t.Fatal("a field boundary can move")
	}
	var want bytes.Buffer
	want.WriteString("qsdm-edge-receipts/v2\x00")
	for _, rc := range receipts {
		for _, s := range []string{rc.ReceiptID, rc.Digest} {
			var n [8]byte
			for i := 0; i < 8; i++ {
				n[7-i] = byte(uint64(len(s)) >> (8 * i))
			}
			want.Write(n[:])
			want.WriteString(s)
		}
		for _, v := range []uint64{rc.Units, rc.MemoryMiB} {
			var n [8]byte
			for i := 0; i < 8; i++ {
				n[7-i] = byte(v >> (8 * i))
			}
			want.Write(n[:])
		}
	}
	sum := sha256.Sum256(want.Bytes())
	if root != hex.EncodeToString(sum[:]) {
		t.Fatal("the root is not the plan's v2 construction")
	}
	full := make([]Receipt, 0, 2)
	for i := len(receipts) - 1; i >= 0; i-- { // out of order: SettlementReceiptsOf sorts
		full = append(full, Receipt{ReceiptID: receipts[i].ReceiptID, Digest: receipts[i].Digest, Units: receipts[i].Units,
			MemoryMiB: receipts[i].MemoryMiB, Resource: ResourceCPU, WorkerID: "w"})
	}
	if got := SettlementReceiptRootV2(SettlementReceiptsOf(full)); got != root {
		t.Fatal("SettlementReceiptsOf does not list the receipts sorted by ID")
	}
	if v1 := AggregateReceipts("relay", ResourceCPU, full, time.Now()).ReceiptRoot; v1 == root {
		t.Fatal("the v2 root equals the v1 root")
	}
}
