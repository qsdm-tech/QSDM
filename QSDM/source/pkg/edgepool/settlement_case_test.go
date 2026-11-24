package edgepool

// Letter case: settlementIdentity lowercases the payout wallets, the Relay key
// and the receipt root, so their letter case is outside the Relay's
// signature. A v1 proof re-spelled in uppercase still verifies (unchanged:
// v1 is refused on chain from the rc1120 rules height); a v2 proof must carry
// them in lowercase.

import (
	"errors"
	"strings"
	"testing"
)

func TestSettlementV2_UppercaseFieldsRefused(t *testing.T) {
	r := newV2Relay(t)
	honest := r.sign(t, r.unsigned(v2Receipts(2), false))
	if err := VerifySettlementPoolProofV2(honest); err != nil {
		t.Fatalf("honest proof: %v", err)
	}
	for _, c := range []struct {
		name   string
		tamper func(p *PoolProof)
	}{
		{"contributor wallet", func(p *PoolProof) { p.ContributorWallet = strings.ToUpper(p.ContributorWallet) }},
		{"Mother Hive wallet", func(p *PoolProof) { p.MotherHiveWallet = strings.ToUpper(p.MotherHiveWallet) }},
		{"ecosystem wallet", func(p *PoolProof) { p.EcosystemWallet = strings.ToUpper(p.EcosystemWallet) }},
		{"Relay public key", func(p *PoolProof) { p.RelayPublicKey = strings.ToUpper(p.RelayPublicKey) }},
		{"receipt root", func(p *PoolProof) { p.ReceiptRoot = strings.ToUpper(p.ReceiptRoot) }},
	} {
		p := honest
		c.tamper(&p)
		// The identity the Relay signed is unchanged: same proof ID.
		if id, err := SettlementProofIDV2(p); err != nil || id != honest.ProofID {
			t.Fatalf("%s: proof id %s (%v), the signed one %s", c.name, id, err, honest.ProofID)
		}
		if err := VerifySettlementPoolProofV2(p); !errors.Is(err, ErrSettlementNotCanonical) {
			t.Fatalf("%s re-spelled under the honest signature: %v", c.name, err)
		}
		// Re-signed by the Relay itself: still refused.
		if err := VerifySettlementPoolProofV2(r.sign(t, p)); !errors.Is(err, ErrSettlementNotCanonical) {
			t.Fatalf("%s signed in uppercase: %v", c.name, err)
		}
	}
}

// v1 is unchanged (a re-spelled v1 proof still passes the v1 verifier); the chain
// refuses every v1 settlement from the rc1120 rules height.
func TestSettlementV1_WalletCaseStillOutsideTheSignature(t *testing.T) {
	r := newV2Relay(t)
	p := r.unsigned(v2Receipts(1), false)
	p.SettlementVersion = SettlementProtocolVersion
	p.TaskID, p.Round, p.Slot = "", 0, 0
	p.RewardDust, p.ContributorDust, p.MotherHiveDust, p.EcosystemDust = 0, 0, 0, 0
	honest := r.signV1(t, p)
	if err := VerifySettlementPoolProof(honest); err != nil {
		t.Fatalf("honest v1: %v", err)
	}
	tampered := honest
	tampered.EcosystemWallet = strings.ToUpper(tampered.EcosystemWallet)
	if err := VerifySettlementPoolProof(tampered); err != nil {
		t.Fatalf("v1 behaviour changed: %v", err)
	}
}
