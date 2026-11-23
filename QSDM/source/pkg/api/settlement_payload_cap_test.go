package api

// rc1120: no Relay settlement passes the task-action route's payload cap,
// v1 or v2, so none can reach a block until the route gets a settlement
// size limit of its own (not in rc1120). The ML-DSA-87
// signature alone is 9,254 hex characters.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/edgepool"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

func TestTaskActionPayloadCap_RefusesEverySettlement(t *testing.T) {
	pk, sk, err := mldsa87.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pk.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	pub := hex.EncodeToString(raw)
	relay, err := edgepool.SettlementRelayID(pub)
	if err != nil {
		t.Fatal(err)
	}
	receipt := edgepool.SettlementReceipt{ReceiptID: strings.Repeat("1", 64), Digest: strings.Repeat("2", 64), Units: 1}
	now := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	for _, version := range []string{edgepool.SettlementProtocolVersion, edgepool.SettlementProtocolVersionV2} {
		// The smallest settlement: one receipt, no receipts attached.
		p := edgepool.PoolProof{Version: edgepool.ProtocolVersion, CoordinatorID: relay, Resource: edgepool.ResourceCPU,
			WindowStart: now.Format(time.RFC3339Nano), WindowEnd: now.Format(time.RFC3339Nano), WorkerCount: 1, JobCount: 1,
			TotalUnits: 1, ReceiptRoot: edgepool.SettlementReceiptRootV2([]edgepool.SettlementReceipt{receipt}),
			ReceiptIDs: []string{receipt.ReceiptID}, SettlementVersion: version, ContributorWallet: strings.Repeat("a", 64),
			MotherHiveWallet: strings.Repeat("b", 64), EcosystemWallet: edgepool.ProductionEcosystemWallet, RelayPublicKey: pub}
		id, canonical := edgepool.SettlementProofID, edgepool.SettlementProofCanonicalBytes
		if version == edgepool.SettlementProtocolVersionV2 {
			p.TaskID, p.Round, p.Slot = "qsdm-edge-worker", 2, 120
			p.RewardDust, p.ContributorDust, p.MotherHiveDust, p.EcosystemDust = 5_000_000, 3_500_000, 750_000, 750_000
			id, canonical = edgepool.SettlementProofIDV2, edgepool.SettlementProofCanonicalBytesV2
		}
		if p.ProofID, err = id(p); err != nil {
			t.Fatal(err)
		}
		msg, err := canonical(p)
		if err != nil {
			t.Fatal(err)
		}
		sig := make([]byte, mldsa87.SignatureSize)
		if err := mldsa87.SignTo(sk, msg, nil, true, sig); err != nil {
			t.Fatal(err)
		}
		p.RelaySignature = hex.EncodeToString(sig)
		payload, err := json.Marshal(map[string]any{"round": 2, "slot": 120, "source": edgepool.SettlementProofSource,
			"resource": "cpu", "submission_value": p.ReceiptRoot, "reward_amount": 0.05, "proof": p})
		if err != nil {
			t.Fatal(err)
		}
		env := capEnv(string(payload))
		env.TaskID, env.Action = "qsdm-edge-worker", "submit"
		if err := validateQSDMTaskActionEnvelope(env); !errors.Is(err, ErrTaskActionPayloadTooLarge) {
			t.Fatalf("%s settlement (%d bytes): %v, want the payload cap", version, len(payload), err)
		}
	}
}
