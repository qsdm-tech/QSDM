package chain

// relay_settlement_v2.go: Relay settlement v2 on chain (the rc1120 rules; the
// proof format is pkg/edgepool settlement_v2.go).
//
// Below the rc1120 rules height a pooled settlement carries a v1 proof, as
// before: the Relay signs who is paid, and the chain pays the Mother Hive's
// payload.reward_amount. From the height only a v2 proof is accepted, and the
// chain pays exactly what its Relay signed: the payload's reward equals the
// signed reward, the three shares equal this chain's 70/15/15 split of it,
// and the task, round and slot are the action's. When the proof carries its
// receipts, the verifier recomputes the receipt root, count and totals
// (edgepool.VerifySettlementPoolProofV2). The caps stay as they were (the
// resource class's MaxRoundReward, the manifest's reward_per_round, the task's
// reward pool).
//
// No settlement reaches a block today: the task-action route refuses a
// payload over 4,096 bytes, and a settlement is over 14 KB. The Relay and Hive
// move to v2, and the route gets a settlement size limit, in their own
// releases.

import (
	"errors"
	"fmt"

	"github.com/blackbeardONE/QSDM/pkg/edgepool"
)

var (
	// ErrRelaySettlementV1Refused: from the rc1120 rules height a pooled
	// settlement must carry a v2 proof.
	ErrRelaySettlementV1Refused = errors.New("chain: a v1 Relay settlement proof is refused from the rc1120 rules height")
	// ErrRelaySettlementNotSigned: the settlement would pay what its Relay did
	// not sign, or for another task round.
	ErrRelaySettlementNotSigned = errors.New("chain: the Relay settlement does not match what its Relay signed")
)

// pooledSettlementSplitDust is the 70/15/15 split of a pooled settlement
// reward, in dust: contributor, Mother Hive, ecosystem (the remainder).
func pooledSettlementSplitDust(rewardDust uint64) (contributor, motherHive, ecosystem uint64) {
	contributor = rewardDust * 70 / 100
	motherHive = rewardDust * 15 / 100
	return contributor, motherHive, rewardDust - contributor - motherHive
}

// checkRelaySettlementV2 is the proof check of a pooled settlement at or
// above the rc1120 rules height, in place of the v1 check: a v2 proof that
// verifies, settling the action's task round, paying exactly the payload's
// reward split as this chain splits it.
func checkRelaySettlementV2(action TaskAction, payload taskActionPayload, proof edgepool.PoolProof) error {
	if proof.SettlementVersion != edgepool.SettlementProtocolVersionV2 {
		return fmt.Errorf("%w (proof version %q)", ErrRelaySettlementV1Refused, proof.SettlementVersion)
	}
	if err := edgepool.VerifySettlementPoolProofV2(proof); err != nil {
		return fmt.Errorf("chain: verify Relay settlement proof: %w", err)
	}
	if proof.TaskID != action.TaskID || proof.Round != payload.Round || proof.Slot != payload.Slot {
		return fmt.Errorf("%w: signed for task %q round %d slot %d, submitted for task %q round %d slot %d",
			ErrRelaySettlementNotSigned, proof.TaskID, proof.Round, proof.Slot, action.TaskID, payload.Round, payload.Slot)
	}
	rewardDust := balanceToDust(payload.RewardAmount)
	if rewardDust != proof.RewardDust {
		return fmt.Errorf("%w: the payload pays %d dust, the Relay signed %d", ErrRelaySettlementNotSigned, rewardDust, proof.RewardDust)
	}
	contributor, motherHive, ecosystem := pooledSettlementSplitDust(rewardDust)
	if contributor != proof.ContributorDust || motherHive != proof.MotherHiveDust || ecosystem != proof.EcosystemDust {
		return fmt.Errorf("%w: the Relay signed the shares %d/%d/%d, the chain pays %d/%d/%d", ErrRelaySettlementNotSigned,
			proof.ContributorDust, proof.MotherHiveDust, proof.EcosystemDust, contributor, motherHive, ecosystem)
	}
	return nil
}
