import type { QsdmMinerBondMode } from 'main/services/qsdmMinerEnrollment';

// What Hive calls the two ways to put up the mining deposit (the protocol's
// enrollment bond), in the start window and in messages.
export const QSDM_MINER_BOND_MODE_LABELS: Record<QsdmMinerBondMode, string> = {
  mining_rewards: 'Pay from my rewards',
  upfront: 'Pay now',
};

// The fee of the enrollment transaction when the deposit is paid at once.
export const QSDM_MINER_ENROLL_FEE_CELL = 0.001;

export type QsdmMinerStartPrompt = {
  title: string;
  message: string;
  detail: string;
  // The last button cancels; the others follow bondModes.
  buttons: string[];
  bondModes: QsdmMinerBondMode[];
};

// The one window Hive shows before it enrolls a graphics card. A wallet that
// cannot pay the deposit now has nothing to choose: its first rewards become
// the deposit, so it gets a plain "Start mining". Only a wallet that can pay
// now is asked how.
export const buildQsdmMinerStartPrompt = ({
  requiredCell,
  balanceCell,
  canBondFromRewards,
  gpuName,
  unbondWindow,
}: {
  requiredCell: number;
  balanceCell: number;
  canBondFromRewards: boolean;
  gpuName?: string;
  unbondWindow: string;
}): QsdmMinerStartPrompt => {
  const canPayNow = balanceCell >= requiredCell + QSDM_MINER_ENROLL_FEE_CELL;
  if (!canPayNow && !canBondFromRewards) {
    throw new Error(
      `Mining needs a deposit of ${requiredCell} CELL and a fee of ${QSDM_MINER_ENROLL_FEE_CELL} CELL. This wallet has ${balanceCell} CELL.`
    );
  }

  const about =
    `The deposit stays yours. If you unenroll this graphics card later, it comes back after ${unbondWindow}. ` +
    'A miner that sends false proofs loses it.\n\n' +
    `Graphics card: ${gpuName || 'NVIDIA GPU'}`;

  if (!canPayNow) {
    return {
      title: 'Start mining',
      message: 'Mining is free to start.',
      detail:
        `Your first ${requiredCell} CELL of mining rewards are kept as a deposit. Everything you mine after that is yours to spend. ` +
        `Until the deposit is full, rewards come in more slowly.\n\n${about}`,
      buttons: ['Start mining', 'Cancel'],
      bondModes: ['mining_rewards'],
    };
  }

  if (!canBondFromRewards) {
    return {
      title: 'Start mining',
      message: `Mining needs a deposit of ${requiredCell} CELL.`,
      detail: `It is taken from your wallet now, with a fee of ${QSDM_MINER_ENROLL_FEE_CELL} CELL.\n\n${about}`,
      buttons: [QSDM_MINER_BOND_MODE_LABELS.upfront, 'Cancel'],
      bondModes: ['upfront'],
    };
  }

  return {
    title: 'Start mining',
    message: `How do you want to pay the ${requiredCell} CELL mining deposit?`,
    detail:
      `${QSDM_MINER_BOND_MODE_LABELS.mining_rewards}: costs nothing now. Your first ${requiredCell} CELL of rewards become the deposit, and rewards come in more slowly until it is full.\n\n` +
      `${QSDM_MINER_BOND_MODE_LABELS.upfront}: takes ${requiredCell} CELL and a fee of ${QSDM_MINER_ENROLL_FEE_CELL} CELL from your wallet. You mine at full speed, and every reward is yours to spend.\n\n${about}`,
    buttons: [
      QSDM_MINER_BOND_MODE_LABELS.mining_rewards,
      QSDM_MINER_BOND_MODE_LABELS.upfront,
      'Cancel',
    ],
    bondModes: ['mining_rewards', 'upfront'],
  };
};
