/**
 * @jest-environment node
 */
import { buildQsdmMinerStartPrompt } from './qsdmMinerStartPrompt';

const base = {
  requiredCell: 10,
  canBondFromRewards: true,
  gpuName: 'NVIDIA GeForce RTX 5060 Ti',
  unbondWindow: '201,600 blocks (about 23 days)',
};

describe('the window before a graphics card is enrolled', () => {
  it.each([0, 9, 10, 10.0009])(
    'asks a wallet with %p CELL nothing: mining is free to start',
    (balanceCell) => {
      const prompt = buildQsdmMinerStartPrompt({ ...base, balanceCell });

      expect(prompt.message).toBe('Mining is free to start.');
      expect(prompt.buttons).toEqual(['Start mining', 'Cancel']);
      expect(prompt.bondModes).toEqual(['mining_rewards']);
      expect(prompt.detail).toContain(
        'Your first 10 CELL of mining rewards are kept as a deposit. Everything you mine after that is yours to spend.'
      );
      expect(prompt.detail).toContain('more slowly');
      expect(prompt.detail).toContain('201,600 blocks (about 23 days)');
      expect(prompt.detail).toContain('NVIDIA GeForce RTX 5060 Ti');
    }
  );

  it('lets a wallet that can pay the deposit and the fee choose', () => {
    const prompt = buildQsdmMinerStartPrompt({ ...base, balanceCell: 10.001 });

    expect(prompt.buttons).toEqual([
      'Pay from my rewards',
      'Pay now',
      'Cancel',
    ]);
    expect(prompt.bondModes).toEqual(['mining_rewards', 'upfront']);
  });

  it('never offers rewards when the network does not', () => {
    const prompt = buildQsdmMinerStartPrompt({
      ...base,
      balanceCell: 50,
      canBondFromRewards: false,
    });

    expect(prompt.buttons).toEqual(['Pay now', 'Cancel']);
    expect(prompt.bondModes).toEqual(['upfront']);
    expect(() =>
      buildQsdmMinerStartPrompt({
        ...base,
        balanceCell: 3,
        canBondFromRewards: false,
      })
    ).toThrow(
      'Mining needs a deposit of 10 CELL and a fee of 0.001 CELL. This wallet has 3 CELL.'
    );
  });

  it('keeps one cancel button, always the last one', () => {
    [0, 50].forEach((balanceCell) => {
      const { buttons, bondModes } = buildQsdmMinerStartPrompt({
        ...base,
        balanceCell,
      });
      expect(buttons).toHaveLength(bondModes.length + 1);
      expect(buttons[buttons.length - 1]).toBe('Cancel');
    });
  });
});
