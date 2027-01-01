import { describeQsdmMinerDeposit } from './qsdmMinerDeposit';

const filling = {
  ready: true,
  phase: 'active' as const,
  requiredStakeCell: 10,
  bondedStakeCell: 3.2,
  bondMode: 'mining_rewards' as const,
  fullyBonded: false,
  deferredBondAvailable: true,
};

describe('describeQsdmMinerDeposit', () => {
  it('shows how full the deposit is while rewards fill it', () => {
    expect(describeQsdmMinerDeposit(filling)).toMatchObject({
      text: '3.2 of 10 CELL',
      percent: 32,
      note: expect.stringContaining('fill the deposit first'),
    });
    expect(
      describeQsdmMinerDeposit({ ...filling, bondedStakeCell: 0 })
    ).toMatchObject({ text: '0 of 10 CELL', percent: 0 });
    expect(
      describeQsdmMinerDeposit({ ...filling, bondedStakeCell: undefined })
    ).toMatchObject({ text: '0 of 10 CELL', percent: 0 });
  });

  it('never rounds an almost full deposit up to full', () => {
    expect(
      describeQsdmMinerDeposit({ ...filling, bondedStakeCell: 9.99999999 })
    ).toMatchObject({ text: '9.999 of 10 CELL', percent: 99 });
  });

  it('says when it is full', () => {
    expect(
      describeQsdmMinerDeposit({
        ...filling,
        bondedStakeCell: 10,
        fullyBonded: true,
      })
    ).toEqual({ text: 'Full: 10 CELL' });
    expect(
      describeQsdmMinerDeposit({
        ...filling,
        bondMode: 'upfront',
        bondedStakeCell: 10,
        fullyBonded: undefined,
      })
    ).toEqual({ text: 'Full: 10 CELL' });
  });

  it('does not promise that rewards refill a deposit paid from the wallet', () => {
    expect(
      describeQsdmMinerDeposit({
        ...filling,
        bondMode: 'upfront',
        bondedStakeCell: 8,
      })
    ).toEqual({ text: '8 of 10 CELL' });
  });

  it('tells a new miner that the start is free, when the network offers it', () => {
    const fresh = {
      ready: false,
      requiredStakeCell: 10,
      deferredBondAvailable: true,
    };
    expect(describeQsdmMinerDeposit(fresh)).toMatchObject({
      text: '10 CELL, from your first rewards',
      note: expect.stringContaining('free to start'),
    });
    expect(
      describeQsdmMinerDeposit({ ...fresh, deferredBondAvailable: false })
    ).toEqual({ text: '10 CELL needed to start' });
  });

  it('shows a deposit that is being returned', () => {
    expect(
      describeQsdmMinerDeposit({
        ...filling,
        ready: false,
        phase: 'pending_unbond',
        bondedStakeCell: 10,
      })
    ).toEqual({ text: '10 CELL, on its way back to you' });
  });

  it('shows nothing while the network status is unknown', () => {
    expect(describeQsdmMinerDeposit(undefined)).toBeUndefined();
    expect(
      describeQsdmMinerDeposit({ ready: false, requiredStakeCell: 0 })
    ).toBeUndefined();
  });
});
