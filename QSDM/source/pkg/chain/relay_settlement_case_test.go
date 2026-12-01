package chain

// Wallet letter case: the Relay's signature does not bind the letter case of the
// payout wallets (the signed identity lowercases them), while the chain
// credits them by their exact spelling. From the rc1120 rules height only a
// v2 proof settles, and a v2 proof must spell its wallets, Relay key and
// receipt root in lowercase hex (edgepool.checkSettlementSpellingV2).

import (
	"errors"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/edgepool"
)

// A v2 proof at the height: the submitter re-spells a
// wallet in uppercase and reuses the Relay's signature. Refused; nothing is
// paid, and the honest proof still settles afterwards. (The Mother Hive
// wallet is the submitter's own; edgepool's test covers its spelling.)
func TestRelaySettlementV2_WalletCaseRefused(t *testing.T) {
	setRC1120ForTest(t, v2H)
	s := newV2Settler(t, 0x41)
	for _, c := range []struct {
		name   string
		tamper func(p *edgepool.PoolProof)
	}{
		{"ecosystem wallet", func(p *edgepool.PoolProof) { p.EcosystemWallet = strings.ToUpper(p.EcosystemWallet) }},
		{"contributor wallet", func(p *edgepool.PoolProof) { p.ContributorWallet = strings.ToUpper(p.ContributorWallet) }},
		{"one letter", func(p *edgepool.PoolProof) { p.EcosystemWallet = "651A" + p.EcosystemWallet[4:] }},
	} {
		t.Run(c.name, func(t *testing.T) {
			store, accounts := s.store(t)
			honest := s.v2(t, v2SettlementReceipts(2), false, "qsdm-edge-worker", 16, 1000, 0.05, nil)
			tampered := honest
			c.tamper(&tampered)
			if tampered.RelaySignature != honest.RelaySignature || tampered.ProofID != honest.ProofID {
				t.Fatal("the re-spelled proof must reuse the honest signature and proof id")
			}
			err := s.settle(t, store, accounts, tampered, 16, 1000, 0.05, v2H+1)
			if !errors.Is(err, edgepool.ErrSettlementNotCanonical) || v2Paid(t, store, accounts) {
				t.Fatalf("re-spelled %s: %v", c.name, err)
			}
			for _, addr := range []string{tampered.ContributorWallet, tampered.MotherHiveWallet, tampered.EcosystemWallet} {
				if strings.ToLower(addr) != addr && v2Balance(accounts, addr) != 0 {
					t.Fatalf("credited the unspendable spelling %s", addr)
				}
			}
			if err := s.settle(t, store, accounts, honest, 16, 1000, 0.05, v2H+1); err != nil || !v2Paid(t, store, accounts) {
				t.Fatalf("honest proof after the refusal: %v", err)
			}
		})
	}
}

// A Relay that itself signs an uppercase wallet is refused too: from the
// height every credited wallet is the lowercase spelling a key can spend.
func TestRelaySettlementV2_SignedUppercaseWalletRefused(t *testing.T) {
	setRC1120ForTest(t, v2H)
	s := newV2Settler(t, 0x42)
	store, accounts := s.store(t)
	proof := s.v2(t, v2SettlementReceipts(1), false, "qsdm-edge-worker", 16, 1000, 0.05, func(p *edgepool.PoolProof) {
		p.ContributorWallet = strings.ToUpper(p.ContributorWallet)
	})
	if err := s.settle(t, store, accounts, proof, 16, 1000, 0.05, v2H+1); !errors.Is(err, edgepool.ErrSettlementNotCanonical) || v2Paid(t, store, accounts) {
		t.Fatalf("Relay-signed uppercase wallet: %v", err)
	}
}
