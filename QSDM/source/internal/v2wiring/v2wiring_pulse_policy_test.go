package v2wiring_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/pulse"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// AttachToProducer installs the PULSE join policy against the producer's own enrollment registry: a join from an
// owner without an active enrollment is not taken into the mempool; once the owner enrolls, it is.
func TestAttachToProducerInstallsPulseJoinPolicy(t *testing.T) {
	r := buildRig(t, 0)
	poolKey, _ := pulse.NewKeyPair()
	if err := chain.SetPulseParams(chain.PulseParams{ActivationHeight: 1, PayeeEpochCapDust: 1, ReclaimAfterBlocks: 1,
		Pools: []pulse.PoolEntry{{ID: poolKey.ID(), PublicKey: hex.EncodeToString(poolKey.Pub.Bytes())}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = chain.SetPulseParams(chain.PulseParams{})
		chain.SetPulseAdmissionState(nil, nil)
		chain.SetPulseAdmissionEnrollment(nil)
	})
	member, _ := pulse.NewKeyPair()
	payload, _ := json.Marshal(chain.PulseAction{Op: "join", Pool: string(poolKey.ID())})
	tx := &mempool.Tx{ID: "join", Sender: string(member.ID()), ContractID: chain.PulseContractID, Payload: payload,
		PublicKey: hex.EncodeToString(member.Pub.Bytes())}
	sig, err := member.Sign("", chain.PulseTxSigningBytes(tx))
	if err != nil {
		t.Fatal(err)
	}
	tx.Signature = hex.EncodeToString(sig)

	admit := chain.PulseAdmissionChecker(nil)
	if err := admit(tx); !errors.Is(err, chain.ErrPulseNotEnrolled) {
		t.Fatalf("join from an owner without an enrollment: %v", err)
	}
	if err := r.w.EnrollmentState.ApplyEnroll(enrollment.EnrollmentRecord{NodeID: "rig-1", Owner: string(member.ID()),
		GPUUUID: "GPU-1", BondMode: enrollment.BondModeMiningRewards, RequiredStakeDust: mining.MinEnrollStakeDust}); err != nil {
		t.Fatal(err)
	}
	if err := admit(tx); err != nil {
		t.Fatalf("join from an enrolled owner: %v", err)
	}
}
