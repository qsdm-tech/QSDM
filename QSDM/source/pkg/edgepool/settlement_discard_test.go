package edgepool

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A pending proof the chain can no longer accept must not hold up newer
// receipts, but it stays the same proof for as long as the chain may accept it.
func TestPendingSettlementProofExpiresAfterChainLimit(t *testing.T) {
	relay := newAgedSettlementRelay(t)
	now := time.Now().UTC()
	bindAgedSettlementRelay(t, relay, now)
	old := appendTestSettlementReceipt(t, relay, "job-old", now)
	first, err := relay.LatestSettlementProof(ResourceCPU, now)
	if err != nil {
		t.Fatal(err)
	}
	fresh := appendTestSettlementReceipt(t, relay, "job-fresh", now.Add(24*time.Hour))

	same, err := relay.LatestSettlementProof(ResourceCPU, now.Add(24*time.Hour+30*time.Minute))
	if err != nil || same.ProofID != first.ProofID {
		t.Fatalf("before the limit: proof %s, %v; want the pending proof %s", same.ProofID, err, first.ProofID)
	}
	next, err := relay.LatestSettlementProof(ResourceCPU, now.Add(25*time.Hour+time.Minute))
	if err != nil {
		t.Fatalf("after the limit: %v", err)
	}
	if next.ProofID == first.ProofID || len(next.ReceiptIDs) != 1 || next.ReceiptIDs[0] != fresh.ReceiptID {
		t.Fatalf("after the limit the proof carries %v, want only %s (not the expired %s)", next.ReceiptIDs, fresh.ReceiptID, old.ReceiptID)
	}
}

func TestDiscardSettlementProofReturnsReceiptsToQueue(t *testing.T) {
	relay := newAgedSettlementRelay(t)
	now := time.Now().UTC()
	bindAgedSettlementRelay(t, relay, now)
	first := appendTestSettlementReceipt(t, relay, "job-1", now.Add(-10*time.Minute))
	refused, err := relay.LatestSettlementProof(ResourceCPU, now)
	if err != nil {
		t.Fatal(err)
	}
	second := appendTestSettlementReceipt(t, relay, "job-2", now)

	if _, err := relay.DiscardSettlementProofForMother("mother-" + strings.Repeat("9", 24), SettlementDiscardRequest{
		Version: SettlementProtocolVersion, ProofID: refused.ProofID,
	}); !errors.Is(err, errSettlementProofNotFound) {
		t.Fatalf("another Mother Hive discarded the proof: %v", err)
	}
	result, err := relay.DiscardSettlementProof(SettlementDiscardRequest{Version: SettlementProtocolVersion, ProofID: strings.ToUpper(refused.ProofID)})
	if err != nil || !result.OK || result.ReleasedReceipts != 1 || result.Resource != ResourceCPU {
		t.Fatalf("discard = %+v, %v", result, err)
	}

	// The discard survives a restart, and the next proof has both receipts.
	reopened, err := NewRelay(relay.config)
	if err != nil {
		t.Fatal(err)
	}
	next, err := reopened.LatestSettlementProof(ResourceCPU, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(next.ReceiptIDs, " "); next.ProofID == refused.ProofID || len(next.ReceiptIDs) != 2 ||
		!strings.Contains(got, first.ReceiptID) || !strings.Contains(got, second.ReceiptID) {
		t.Fatalf("next proof carries %v, want both receipts", next.ReceiptIDs)
	}

	// An acknowledged proof is paid: it cannot be discarded.
	if _, err := reopened.AcknowledgeSettlementProof(SettlementAckRequest{Version: SettlementProtocolVersion, ProofID: next.ProofID}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.DiscardSettlementProof(SettlementDiscardRequest{Version: SettlementProtocolVersion, ProofID: next.ProofID}); !errors.Is(err, errSettlementProofNotFound) {
		t.Fatalf("an acknowledged proof was discarded: %v", err)
	}
	if _, err := reopened.LatestSettlementProof(ResourceCPU, now); !errors.Is(err, errNoSettlementReceipts) {
		t.Fatalf("receipts of an acknowledged proof came back: %v", err)
	}
}

func TestDiscardSettlementProofEndpoint(t *testing.T) {
	relay := newAgedSettlementRelay(t)
	now := time.Now().UTC()
	bindAgedSettlementRelay(t, relay, now)
	appendTestSettlementReceipt(t, relay, "job-1", now)
	proof, err := relay.LatestSettlementProof(ResourceCPU, now)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(relay.Handler())
	defer server.Close()
	body, err := json.Marshal(SettlementDiscardRequest{Version: SettlementProtocolVersion, ProofID: proof.ProofID})
	if err != nil {
		t.Fatal(err)
	}

	unsigned, err := http.Post(server.URL+"/v1/proofs/discard", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	unsigned.Body.Close()
	if unsigned.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned discard: status %d, want 401", unsigned.StatusCode)
	}
	for i, want := range []int{http.StatusOK, http.StatusNotFound} {
		response := signedScopedMotherRequest(t, server, http.MethodPost, "/v1/proofs/discard", testMotherToken(), "", body)
		response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("discard %d: status %d, want %d", i+1, response.StatusCode, want)
		}
	}
}
