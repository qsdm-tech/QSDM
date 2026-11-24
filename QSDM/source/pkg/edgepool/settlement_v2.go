package edgepool

// settlement_v2.go: Relay settlement v2 (the rc1120 rules).
//
// A v1 proof signs who is paid (the three wallets) and a receipt root; the
// amount paid is the Mother Hive's payload.reward_amount. A v2 proof also signs the task, round and
// slot it settles and the amounts it pays (the reward and its three shares,
// in CELL dust), under its own domain and proof-ID prefix, so a v2 signature
// never passes as v1 nor the reverse. Its receipt root commits each receipt's
// ID, digest, units and memory with every field length-prefixed, and when the
// proof carries its receipts (Receipts) the verifier recomputes the root, the
// count, the IDs and the unit and memory totals from them. Receipts are not
// required: where they do not travel, the root stays the authorized Relay's
// claim. What stays trusted either way is the authorized Relay's claim that
// the receipts are real verified work.
//
// From the rc1120 rules height the chain accepts only v2 and pays exactly the
// signed amounts (pkg/chain relay_settlement_v2.go); below it v1, as before.
// The Relay keeps building v1 until its own release moves it to v2.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	settlementProofIDPrefixV2  = "QSDM-EDGE-SETTLEMENT-ID/v2\x00"
	settlementReceiptsDomainV2 = "qsdm-edge-receipts/v2\x00"
)

// ErrSettlementReceiptsMismatch is returned when the receipts a v2 proof
// carries do not reproduce what its Relay signed.
var ErrSettlementReceiptsMismatch = errors.New("settlement receipts do not match the signed proof")

// SettlementReceipt is one receipt as a v2 receipt root commits it.
type SettlementReceipt struct {
	ReceiptID string `json:"receipt_id"`
	Digest    string `json:"digest"`
	Units     uint64 `json:"units"`
	MemoryMiB uint64 `json:"memory_mib"`
}

// SettlementReceiptsOf lists receipts as a v2 settlement carries them, sorted
// by receipt ID.
func SettlementReceiptsOf(receipts []Receipt) []SettlementReceipt {
	out := make([]SettlementReceipt, 0, len(receipts))
	for _, r := range receipts {
		out = append(out, SettlementReceipt{ReceiptID: r.ReceiptID, Digest: r.Digest, Units: r.Units, MemoryMiB: r.MemoryMiB})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ReceiptID < out[j].ReceiptID })
	return out
}

// SettlementReceiptRootV2 is the receipt root a v2 settlement signs (hex):
// sha256("qsdm-edge-receipts/v2\x00" || for each receipt in the order given:
// len(id) || id || len(digest) || digest || units || memory_mib), every length
// and number as 8 big-endian bytes. Unlike the v1 root (AggregateReceipts) it
// commits each receipt's units and memory, and no field boundary can move. A
// settlement lists its receipts sorted by ID, as its receipt_ids.
func SettlementReceiptRootV2(receipts []SettlementReceipt) string {
	h := sha256.New()
	h.Write([]byte(settlementReceiptsDomainV2))
	var n [8]byte
	putU64 := func(v uint64) {
		binary.BigEndian.PutUint64(n[:], v)
		h.Write(n[:])
	}
	for _, r := range receipts {
		putU64(uint64(len(r.ReceiptID)))
		h.Write([]byte(r.ReceiptID))
		putU64(uint64(len(r.Digest)))
		h.Write([]byte(r.Digest))
		putU64(r.Units)
		putU64(r.MemoryMiB)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// settlementProofIdentityV2 is the v1 identity plus what v2 binds: the task
// round it settles and the amounts it pays, in dust.
type settlementProofIdentityV2 struct {
	settlementProofIdentity
	TaskID          string `json:"task_id"`
	Round           uint64 `json:"round"`
	Slot            uint64 `json:"slot"`
	RewardDust      uint64 `json:"reward_dust"`
	ContributorDust uint64 `json:"contributor_dust"`
	MotherHiveDust  uint64 `json:"mother_hive_dust"`
	EcosystemDust   uint64 `json:"ecosystem_dust"`
}

type settlementProofSignedBodyV2 struct {
	Domain  string                    `json:"domain"`
	ProofID string                    `json:"proof_id"`
	Proof   settlementProofIdentityV2 `json:"proof"`
}

func settlementIdentityV2(proof PoolProof) settlementProofIdentityV2 {
	return settlementProofIdentityV2{
		settlementProofIdentity: settlementIdentity(proof),
		TaskID:                  proof.TaskID,
		Round:                   proof.Round,
		Slot:                    proof.Slot,
		RewardDust:              proof.RewardDust,
		ContributorDust:         proof.ContributorDust,
		MotherHiveDust:          proof.MotherHiveDust,
		EcosystemDust:           proof.EcosystemDust,
	}
}

// SettlementProofIDV2 is the deterministic identity of a v2 payout batch (its
// own prefix: never a v1 proof ID). Signatures and receipts are excluded.
func SettlementProofIDV2(proof PoolProof) (string, error) {
	raw, err := json.Marshal(settlementIdentityV2(proof))
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(append([]byte(settlementProofIDPrefixV2), raw...))
	return hex.EncodeToString(digest[:]), nil
}

// SettlementProofCanonicalBytesV2 is the exact message a Relay signs for a v2
// proof: the v2 domain, the proof ID and the v2 identity.
func SettlementProofCanonicalBytesV2(proof PoolProof) ([]byte, error) {
	return json.Marshal(settlementProofSignedBodyV2{
		Domain:  SettlementProtocolVersionV2,
		ProofID: strings.ToLower(proof.ProofID),
		Proof:   settlementIdentityV2(proof),
	})
}

// ErrSettlementNotCanonical refuses a v2 proof whose payout wallets, Relay
// public key or receipt root are not spelled in lowercase hexadecimal
// (the letter case is otherwise outside the signature).
var ErrSettlementNotCanonical = errors.New("settlement proof wallets, Relay key and receipt root must be lowercase hex")

// checkSettlementSpellingV2: the identity a Relay signs lowercases
// the three payout wallets, its public key and the receipt root
// (settlementIdentity), so their letter case is not signed. The chain credits
// the wallets by their exact spelling (AccountStore keys), so a submitter
// could re-spell a wallet in uppercase under the Relay's untouched signature
// and the share would land in an account no key can spend. A v2 proof must
// therefore carry these fields exactly as signed: lowercase hex, nothing
// around them. The Relay already writes them that way (BindSettlement
// lowercases the wallets; keys and roots come from hex.EncodeToString).
func checkSettlementSpellingV2(proof PoolProof) error {
	for _, f := range []struct{ name, value string }{
		{"contributor wallet", proof.ContributorWallet},
		{"Mother Hive wallet", proof.MotherHiveWallet},
		{"ecosystem wallet", proof.EcosystemWallet},
		{"Relay public key", proof.RelayPublicKey},
		{"receipt root", proof.ReceiptRoot},
	} {
		if !isLowerHex(f.value) {
			return fmt.Errorf("%w: %s", ErrSettlementNotCanonical, f.name)
		}
	}
	return nil
}

// isLowerHex reports whether s is non-empty lowercase hexadecimal only.
func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// addUint64s adds without overflow (ok false on overflow).
func addUint64s(values ...uint64) (sum uint64, ok bool) {
	for _, v := range values {
		if sum+v < sum {
			return 0, false
		}
		sum += v
	}
	return sum, true
}

// VerifySettlementPoolProofV2 verifies a v2 settlement proof: what
// VerifySettlementPoolProof checks for v1, then that it names its task and
// pays a reward that is not zero and that its three shares add up to, its v2
// proof ID and the Relay's signature over the v2 canonical bytes, and, when it
// carries its receipts, that they reproduce its count, receipt IDs, unit and
// memory totals and receipt root. Consensus (pkg/chain) also binds the task,
// round, slot and amounts to the task action that submits it.
func VerifySettlementPoolProofV2(proof PoolProof) error {
	if proof.Version != ProtocolVersion {
		return fmt.Errorf("pool proof version must be %q", ProtocolVersion)
	}
	if proof.SettlementVersion != SettlementProtocolVersionV2 {
		return fmt.Errorf("settlement proof version must be %q", SettlementProtocolVersionV2)
	}
	if err := verifySettlementProofShape(proof); err != nil {
		return err
	}
	if err := checkSettlementSpellingV2(proof); err != nil {
		return err
	}
	if proof.TaskID == "" || proof.TaskID != strings.TrimSpace(proof.TaskID) {
		return errors.New("settlement proof does not name its task")
	}
	if proof.RewardDust == 0 {
		return errors.New("settlement proof pays no reward")
	}
	if sum, ok := addUint64s(proof.ContributorDust, proof.MotherHiveDust, proof.EcosystemDust); !ok || sum != proof.RewardDust {
		return errors.New("settlement proof shares do not add up to its reward")
	}
	expectedID, err := SettlementProofIDV2(proof)
	if err != nil {
		return err
	}
	if !strings.EqualFold(expectedID, proof.ProofID) {
		return errors.New("settlement proof id does not match its canonical contents")
	}
	if err := verifyRelaySignature(proof, SettlementProofCanonicalBytesV2); err != nil {
		return err
	}
	if proof.Receipts != nil {
		return verifySettlementReceipts(proof)
	}
	return nil
}

// verifySettlementReceipts checks that a proof's receipts reproduce what its
// Relay signed: one receipt per job, the proof's receipt IDs in order, the
// unit and memory totals, and the v2 receipt root.
func verifySettlementReceipts(proof PoolProof) error {
	if len(proof.Receipts) != proof.JobCount {
		return fmt.Errorf("%w: %d receipts for a job count of %d", ErrSettlementReceiptsMismatch, len(proof.Receipts), proof.JobCount)
	}
	var units, memory uint64
	for i, receipt := range proof.Receipts {
		if receipt.ReceiptID != proof.ReceiptIDs[i] {
			return fmt.Errorf("%w: receipt %d is %q, the proof lists %q", ErrSettlementReceiptsMismatch, i, receipt.ReceiptID, proof.ReceiptIDs[i])
		}
		var okUnits, okMemory bool
		units, okUnits = addUint64s(units, receipt.Units)
		memory, okMemory = addUint64s(memory, receipt.MemoryMiB)
		if !okUnits || !okMemory {
			return fmt.Errorf("%w: the receipts' totals overflow", ErrSettlementReceiptsMismatch)
		}
	}
	if units != proof.TotalUnits {
		return fmt.Errorf("%w: the receipts hold %d units, the proof %d", ErrSettlementReceiptsMismatch, units, proof.TotalUnits)
	}
	if memory != proof.TotalMemoryMiB {
		return fmt.Errorf("%w: the receipts hold %d MiB, the proof %d", ErrSettlementReceiptsMismatch, memory, proof.TotalMemoryMiB)
	}
	if root := SettlementReceiptRootV2(proof.Receipts); !strings.EqualFold(root, proof.ReceiptRoot) {
		return fmt.Errorf("%w: the receipts' root is %s, the proof signs %s", ErrSettlementReceiptsMismatch, root, proof.ReceiptRoot)
	}
	return nil
}
