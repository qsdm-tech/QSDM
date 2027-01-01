type QsdmMinerDepositEnrollment = {
  ready?: boolean;
  phase?: 'active' | 'pending_unbond' | 'revoked';
  requiredStakeCell?: number;
  bondedStakeCell?: number;
  bondMode?: 'upfront' | 'mining_rewards';
  fullyBonded?: boolean;
  deferredBondAvailable?: boolean;
};

export type QsdmMinerDeposit = {
  // One line, for example "3.2 of 10 CELL".
  text: string;
  // Only while rewards fill the deposit: how full it is, 0 to 100.
  percent?: number;
  note?: string;
};

// Never rounds up: a deposit that is almost full must not read as full.
const formatDepositCell = (cell: number) =>
  (Math.floor(cell * 1000 + 1e-6) / 1000).toLocaleString('en-US', {
    maximumFractionDigits: 3,
  });

// The mining deposit (the protocol's enrollment bond) in plain words.
// undefined: nothing is known yet.
export const describeQsdmMinerDeposit = (
  enrollment?: QsdmMinerDepositEnrollment
): QsdmMinerDeposit | undefined => {
  const required = enrollment?.requiredStakeCell || 0;
  if (!enrollment || !(required > 0)) return undefined;
  const paid = Math.max(0, enrollment.bondedStakeCell || 0);

  if (enrollment.phase === 'pending_unbond') {
    return { text: `${formatDepositCell(paid)} CELL, on its way back to you` };
  }
  if (!enrollment.ready) {
    return enrollment.deferredBondAvailable
      ? {
          text: `${formatDepositCell(required)} CELL, from your first rewards`,
          note: 'Mining is free to start. Your first rewards are kept as a deposit; everything you mine after that is yours to spend.',
        }
      : { text: `${formatDepositCell(required)} CELL needed to start` };
  }
  if (enrollment.fullyBonded || paid >= required) {
    return { text: `Full: ${formatDepositCell(paid)} CELL` };
  }

  const text = `${formatDepositCell(paid)} of ${formatDepositCell(
    required
  )} CELL`;
  if (enrollment.bondMode !== 'mining_rewards') return { text };
  return {
    text,
    percent: Math.floor((paid / required) * 100),
    note: 'Your mining rewards fill the deposit first. When it is full, rewards come in faster and everything you mine is yours to spend.',
  };
};
