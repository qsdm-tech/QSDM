package edgepool

import (
	"strings"
	"testing"
	"time"
)

func newAgedSettlementRelay(t *testing.T) *Relay {
	t.Helper()
	relay, err := NewRelay(RelayConfig{
		ID: "relay-aged", AgentToken: testToken(), MotherToken: testMotherToken(),
		StateDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return relay
}

func bindAgedSettlementRelay(t *testing.T, relay *Relay, now time.Time) {
	t.Helper()
	if _, err := relay.BindSettlement(SettlementBindRequest{
		Version:           SettlementProtocolVersion,
		ContributorWallet: strings.Repeat("a", 64),
		MotherHiveWallet:  strings.Repeat("b", 64),
		EcosystemWallet:   ProductionEcosystemWallet,
	}, now); err != nil {
		t.Fatal(err)
	}
}

// A receipt older than the default one-hour proof window is still settled.
func TestSettlementProofKeepsReceiptOlderThanProofWindow(t *testing.T) {
	relay := newAgedSettlementRelay(t)
	now := time.Now().UTC()
	bindAgedSettlementRelay(t, relay, now)
	receipt := appendTestSettlementReceipt(t, relay, "job-aged", now)

	proof, err := relay.LatestSettlementProof(ResourceCPU, now.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("a two-hour-old verified receipt was not settled: %v", err)
	}
	if len(proof.ReceiptIDs) != 1 || proof.ReceiptIDs[0] != receipt.ReceiptID {
		t.Fatalf("unexpected receipts in proof: %v", proof.ReceiptIDs)
	}
	if err := VerifySettlementPoolProof(proof); err != nil {
		t.Fatalf("aged proof did not verify: %v", err)
	}
}

// A backlog is paid oldest first, one proof window at a time, so each proof
// stays inside the chain's two-hour window rule.
func TestSettlementProofSettlesBacklogOldestFirstWithinSpan(t *testing.T) {
	relay := newAgedSettlementRelay(t)
	now := time.Now().UTC()
	bindAgedSettlementRelay(t, relay, now)
	old := appendTestSettlementReceipt(t, relay, "job-old", now.Add(-5*time.Hour))
	recent := appendTestSettlementReceipt(t, relay, "job-recent", now.Add(-time.Minute))

	first, err := relay.LatestSettlementProof(ResourceCPU, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.ReceiptIDs) != 1 || first.ReceiptIDs[0] != old.ReceiptID {
		t.Fatalf("first proof must hold only the oldest receipt, got %v", first.ReceiptIDs)
	}
	if _, err := relay.AcknowledgeSettlementProof(SettlementAckRequest{
		Version: SettlementProtocolVersion, ProofID: first.ProofID,
	}, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	second, err := relay.LatestSettlementProof(ResourceCPU, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(second.ReceiptIDs) != 1 || second.ReceiptIDs[0] != recent.ReceiptID {
		t.Fatalf("second proof must hold the recent receipt, got %v", second.ReceiptIDs)
	}
}

// A receipt too old for the chain to accept is not put into a proof.
func TestSettlementProofSkipsReceiptPastChainAge(t *testing.T) {
	relay := newAgedSettlementRelay(t)
	now := time.Now().UTC()
	bindAgedSettlementRelay(t, relay, now)
	appendTestSettlementReceipt(t, relay, "job-stale", now.Add(-SettlementReceiptMaxAge-time.Minute))
	if _, err := relay.LatestSettlementProof(ResourceCPU, now); err == nil {
		t.Fatal("a receipt past the chain's settlement age was put into a proof")
	}
}

func TestRelayRefusesMotherTokenEqualToAgentToken(t *testing.T) {
	if _, err := NewRelay(RelayConfig{
		ID: "relay-same", AgentToken: testToken(), MotherToken: testToken(), StateDir: t.TempDir(),
	}); err == nil {
		t.Fatal("a Relay accepted a Mother Hive token equal to the agent token")
	}
}
