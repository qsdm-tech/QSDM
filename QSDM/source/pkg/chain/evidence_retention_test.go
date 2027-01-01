package chain

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func forkWitness(n int, details string) ConsensusEvidence {
	return ConsensusEvidence{Type: EvidenceForkWitness, Height: uint64(n), BlockHashes: []string{"a", "b"}, Details: details}
}

// Evidence that slashes nobody is free to make, so the manager keeps a bounded
// number of such records; one that slashed a validator stays.
func TestEvidenceManager_UnprovenRecordsAreBounded(t *testing.T) {
	proven, validator := makeProofEvidence(t, 7, 1)
	em, _ := makeEvidenceManagerForValidator(t, validator)
	slashed, err := em.Process(proven)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3*maxUnprovenEvidence; i++ {
		if _, err := em.Process(forkWitness(i, "x")); err != nil {
			t.Fatal(err)
		}
		// Refused evidence is recorded too.
		if _, err := em.Process(forkWitness(i, "")); err == nil {
			t.Fatal("a fork witness without details was accepted")
		}
	}
	if n := len(em.List()); n != maxUnprovenEvidence+1 || len(em.records) != n || len(em.order) != n {
		t.Fatalf("%d records listed, %d held, %d ordered; want %d", n, len(em.records), len(em.order), maxUnprovenEvidence+1)
	}
	if r, ok := em.Get(slashed.ID); !ok || r.SlashEvent == nil {
		t.Fatal("the record that slashed a validator was dropped")
	}
	if _, err := em.Process(proven); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("the slashing evidence was taken a second time: %v", err)
	}

	big := strings.Repeat("y", 1<<20)
	for i := 0; i < 40; i++ {
		_, _ = em.Process(forkWitness(i, fmt.Sprint(i)+big))
	}
	if em.unprovenBytes > maxUnprovenEvidenceBytes || len(em.unproven) > 8 {
		t.Fatalf("%d bytes held in %d records, limit %d", em.unprovenBytes, len(em.unproven), maxUnprovenEvidenceBytes)
	}
	sum := 0
	for _, u := range em.unproven {
		sum += u.size
	}
	if sum != em.unprovenBytes {
		t.Fatalf("the byte count is %d, the records add up to %d", em.unprovenBytes, sum)
	}
}

func TestValidateUntrustedEvidence_ForkWitnessSize(t *testing.T) {
	if err := ValidateUntrustedEvidence(forkWitness(1, strings.Repeat("d", maxForkWitnessDetails))); err != nil {
		t.Fatalf("the largest fork witness: %v", err)
	}
	longHash := forkWitness(1, "d")
	longHash.BlockHashes = []string{"a", strings.Repeat("b", maxForkWitnessNameBytes+1)}
	manyHashes := forkWitness(1, "d")
	manyHashes.BlockHashes = make([]string, maxForkWitnessHashes+1)
	longName := forkWitness(1, "d")
	longName.Validator = strings.Repeat("v", maxForkWitnessNameBytes+1)
	withProof := forkWitness(1, "d")
	withProof.Proof = &EquivocationProof{}
	for name, ev := range map[string]ConsensusEvidence{
		"details": forkWitness(1, strings.Repeat("d", maxForkWitnessDetails+1)), "hash": longHash,
		"hashes": manyHashes, "validator": longName, "proof": withProof,
	} {
		if err := ValidateUntrustedEvidence(ev); !errors.Is(err, ErrEvidenceForkWitnessTooLarge) {
			t.Errorf("%s: %v, want ErrEvidenceForkWitnessTooLarge", name, err)
		}
	}
}
