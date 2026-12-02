import {
  describeQsdmBountyMonthlyPrize,
  formatQsdmBountyCell,
  formatQsdmBountyDustAsCell,
  formatQsdmBountyMonthlyPrize,
  getQsdmBountyLeaderboard,
  getQsdmBountyMonthlyTop,
  getQsdmBountyTotal,
  parseQsdmBountyLedger,
  QSDM_BOUNTY_DUST_PER_CELL,
  rankQsdmBountyTies,
  shortenQsdmAddress,
  splitQsdmBountyPrizeDust,
} from './qsdmBountyLedger';
// The same cases (and expectations) as the qsdm.tech bounty page's test, so
// both boards rank ties the same way. The first two use the real payouts.json.
import tieCases from './qsdmBountyLedger.ties.fixture.json';

// A case's payouts, or "live": the real payouts.json of 2026-12-02.
const tiePayouts = (index: number): unknown[] => {
  const { payouts } = tieCases.cases[index];
  return typeof payouts === 'string' ? tieCases.live_payouts : payouts;
};

const A = 'a'.repeat(60) + '1111';
const B = 'b'.repeat(60) + '2222';
const C = `abcd1234${'c'.repeat(52)}ef01`;
const D = 'd'.repeat(64);

const payout = (overrides: Record<string, unknown> = {}) => ({
  tx: 'tx-1',
  block: 1109014,
  time: '2026-11-15T01:47:52Z',
  address: A,
  amount_cell: 1000,
  kind: 'bounty',
  hunter: 'tokenist / swaplaner',
  advisory:
    'https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-324j-w3cm-g7h4',
  ...overrides,
});

const ledgerJson = (
  payouts: unknown[],
  overrides: Record<string, unknown> = {}
) => ({
  schema: 'qsdm.bounty-ledger.v1',
  updated: '2026-11-20T03:00:00Z',
  wallet: '4146b9a5cdb287c46c1ce67f6e377af7d5bc0c5f83cbef7403f0346b5433e301',
  pool_cell: 50000,
  monthly_prizes_cell: [1000, 500, 250],
  links: {
    report: 'https://github.com/qsdm-tech/QSDM/security/advisories/new',
    advisories:
      'https://github.com/qsdm-tech/QSDM/security/advisories?state=published',
    rules: 'https://qsdm.tech/security.html',
    page: 'https://qsdm.tech/bounty.html',
  },
  payouts,
  ...overrides,
});

describe('parseQsdmBountyLedger', () => {
  it('accepts the version 1 ledger and drops unknown fields', () => {
    const ledger = parseQsdmBountyLedger(
      ledgerJson(
        [payout({ extra: 'x' }), payout({ hunter: null, advisory: null })],
        {
          future: true,
        }
      )
    );
    expect(ledger.payouts).toHaveLength(2);
    expect(ledger.payouts[0]).not.toHaveProperty('extra');
    expect(ledger).not.toHaveProperty('future');
    expect(ledger.payouts[1].hunter).toBeNull();
    expect(ledger.pool_cell).toBe(50000);
  });

  it.each([
    ['a wrong schema', ledgerJson([], { schema: 'qsdm.bounty-ledger.v2' })],
    ['a non-object', 'nope'],
    ['a bad wallet', ledgerJson([], { wallet: 'ABC' })],
    ['payouts that are not a list', ledgerJson([], { payouts: {} })],
    ['an http link', ledgerJson([], { links: { report: 'http://x' } })],
    [
      'an uppercase address',
      ledgerJson([payout({ address: A.toUpperCase() })]),
    ],
    ['an unknown kind', ledgerJson([payout({ kind: 'tip' })])],
    ['a zero amount', ledgerJson([payout({ amount_cell: 0 })])],
    ['a string amount', ledgerJson([payout({ amount_cell: '1000' })])],
    ['a bad time', ledgerJson([payout({ time: 'yesterday' })])],
    ['a fractional block', ledgerJson([payout({ block: 1.5 })])],
    [
      'a non-https advisory',
      ledgerJson([payout({ advisory: 'javascript:alert(1)' })]),
    ],
    ['a missing hunter field', ledgerJson([payout({ hunter: undefined })])],
  ])('rejects %s', (_label, raw) => {
    expect(() => parseQsdmBountyLedger(raw)).toThrow(/Bounty ledger/);
  });
});

describe('bounty sums', () => {
  const ledger = parseQsdmBountyLedger(
    ledgerJson([
      payout({
        tx: 't1',
        address: A,
        amount_cell: 1000,
        time: '2026-10-02T00:00:00Z',
      }),
      payout({
        tx: 't2',
        address: A,
        amount_cell: 500,
        kind: 'prize',
        time: '2026-11-01T00:00:00Z',
      }),
      payout({
        tx: 't3',
        address: B,
        amount_cell: 1000,
        hunter: null,
        time: '2026-11-03T00:00:00Z',
      }),
      payout({
        tx: 't4',
        address: B,
        amount_cell: 250,
        hunter: null,
        time: '2026-11-04T00:00:00Z',
      }),
      payout({
        tx: 't5',
        address: C,
        amount_cell: 300,
        hunter: null,
        time: '2026-11-30T23:59:59Z',
      }),
      payout({
        tx: 't6',
        address: D,
        amount_cell: 100,
        hunter: 'old',
        time: '2026-11-10T00:00:00Z',
      }),
      payout({
        tx: 't7',
        address: D,
        amount_cell: 100,
        hunter: 'new',
        time: '2026-12-01T00:00:00Z',
      }),
    ])
  );

  it('totals one wallet, with the prize part apart', () => {
    expect(getQsdmBountyTotal(ledger, [A])).toEqual({
      totalCell: 1500,
      bountyCell: 1000,
      prizeCell: 500,
      payouts: 2,
    });
  });

  it('totals several wallets and ignores case and blanks', () => {
    expect(
      getQsdmBountyTotal(ledger, [A.toUpperCase(), B, '', undefined]).totalCell
    ).toBe(2750);
  });

  it('gives 0 for a wallet with no payouts', () => {
    expect(getQsdmBountyTotal(ledger, ['e'.repeat(64)]).totalCell).toBe(0);
    expect(getQsdmBountyTotal(ledger, []).payouts).toBe(0);
  });

  it('ranks hunters by total CELL and marks the user', () => {
    const rows = getQsdmBountyLeaderboard(ledger, [B]);
    expect(
      rows.map((row) => [row.rank, row.hunter, row.totalCell, row.reports])
    ).toEqual([
      [1, 'tokenist / swaplaner', 1500, 1],
      [2, shortenQsdmAddress(B), 1250, 2],
      [3, shortenQsdmAddress(C), 300, 1],
      [4, 'new', 200, 2],
    ]);
    expect(rows.map((row) => row.isYou)).toEqual([false, true, false, false]);
  });

  it('keeps the leaderboard to the asked size', () => {
    expect(getQsdmBountyLeaderboard(ledger, [], 2)).toHaveLength(2);
  });

  it('picks this UTC month top 3 from bounty payouts only', () => {
    const rows = getQsdmBountyMonthlyTop(
      ledger,
      [C],
      new Date('2026-11-20T12:00:00Z')
    );
    expect(
      rows.map((row) => [row.hunter, row.totalCell, row.prizeCell, row.isYou])
    ).toEqual([
      [shortenQsdmAddress(B), 1250, 1000, false],
      [shortenQsdmAddress(C), 300, 500, true],
      ['old', 100, 250, false],
    ]);
  });

  it('is empty for a month with no bounties', () => {
    expect(
      getQsdmBountyMonthlyTop(ledger, [], new Date('2027-02-01T00:00:00Z'))
    ).toEqual([]);
  });
});

describe('ties share places', () => {
  it('gives equal CELL one shared rank, 1, 1, 3 style', () => {
    expect(rankQsdmBountyTies([400, 400, 300, 300, 300, 100])).toEqual([
      { rank: 1, places: 2 },
      { rank: 1, places: 2 },
      { rank: 3, places: 3 },
      { rank: 3, places: 3 },
      { rank: 3, places: 3 },
      { rank: 6, places: 1 },
    ]);
    expect(rankQsdmBountyTies([])).toEqual([]);
  });

  describe.each(tieCases.cases.map((c, index) => [c.name, c, index] as const))(
    '%s',
    (_name, c, index) => {
      const ledger = parseQsdmBountyLedger(
        ledgerJson(tiePayouts(index), {
          monthly_prizes_cell: tieCases.monthly_prizes_cell,
        })
      );

      it('this month: shared ranks, every tied hunter in the top 3 shown', () => {
        const rows = getQsdmBountyMonthlyTop(ledger, [], new Date(c.now));
        expect(
          rows.map((row) => ({
            rank: row.rank,
            address: row.address,
            tied: row.tied,
            places: row.places,
            prizes: row.placePrizesCell,
            share_dust: row.prizeDust,
          }))
        ).toEqual(c.month.filter((row) => row.rank <= 3));
        rows.forEach((row) =>
          expect(row.prizeCell).toBe(row.prizeDust / QSDM_BOUNTY_DUST_PER_CELL)
        );
      });

      it('all time: shared ranks', () => {
        expect(
          getQsdmBountyLeaderboard(ledger, []).map((row) => ({
            rank: row.rank,
            address: row.address,
          }))
        ).toEqual(c.alltime);
      });
    }
  );

  it('keeps every hunter tied at the last rank shown', () => {
    const ledger = parseQsdmBountyLedger(ledgerJson(tiePayouts(4)));
    expect(
      getQsdmBountyLeaderboard(ledger, [], 2).map((row) => row.rank)
    ).toEqual([1, 2, 2, 2]);
    expect(getQsdmBountyLeaderboard(ledger, [], 1)).toHaveLength(1);
  });

  it('splits the prizes of the places a tie spans equally, in dust', () => {
    expect(splitQsdmBountyPrizeDust([1000, 500], 2)).toBe(75_000_000_000);
    expect(splitQsdmBountyPrizeDust([250], 2)).toBe(12_500_000_000);
    // 175,000,000,000 dust / 3: each gets the floor, 1 dust stays in the fund.
    expect(splitQsdmBountyPrizeDust([1000, 500, 250], 3)).toBe(58_333_333_333);
    expect(splitQsdmBountyPrizeDust([1000], 1)).toBe(100_000_000_000);
    expect(splitQsdmBountyPrizeDust([], 2)).toBe(0);
    expect(splitQsdmBountyPrizeDust([1000], 0)).toBe(0);
  });

  it('shows dust as CELL, trailing zeros trimmed', () => {
    expect(formatQsdmBountyDustAsCell(75_000_000_000)).toBe('750');
    expect(formatQsdmBountyDustAsCell(100_000_000_000)).toBe('1,000');
    expect(formatQsdmBountyDustAsCell(58_333_333_333)).toBe('583.33333333');
    expect(formatQsdmBountyDustAsCell(12_550_000_000)).toBe('125.5');
    expect(formatQsdmBountyDustAsCell(1)).toBe('0.00000001');
    expect(formatQsdmBountyDustAsCell(0)).toBe('0');
    expect(formatQsdmBountyDustAsCell(-5)).toBe('0');
    expect(formatQsdmBountyDustAsCell(1.5)).toBe('0');
  });

  it('names the shared places in the prize column', () => {
    const at = (index: number, now: string) =>
      getQsdmBountyMonthlyTop(
        parseQsdmBountyLedger(ledgerJson(tiePayouts(index))),
        [],
        new Date(now)
      ).map(formatQsdmBountyMonthlyPrize);
    expect(at(2, '2026-12-20T00:00:00Z')).toEqual([
      'Tied 1st–2nd: 750 CELL each',
      'Tied 1st–2nd: 750 CELL each',
      '250 CELL',
    ]);
    expect(at(3, '2026-12-20T00:00:00Z')).toEqual([
      '1,000 CELL',
      '500 CELL',
      'Tied 3rd–4th: 125 CELL each',
      'Tied 3rd–4th: 125 CELL each',
    ]);
    expect(at(4, '2026-12-31T23:59:59Z')).toEqual([
      '1,000 CELL',
      'Tied 2nd–4th: 250 CELL each',
      'Tied 2nd–4th: 250 CELL each',
      'Tied 2nd–4th: 250 CELL each',
    ]);
    expect(at(6, '2026-12-20T00:00:00Z')).toEqual([
      'Tied 1st–3rd: 583.33333333 CELL each',
      'Tied 1st–3rd: 583.33333333 CELL each',
      'Tied 1st–3rd: 583.33333333 CELL each',
    ]);
  });

  it('explains a tied prize in the tooltip', () => {
    const rows = (index: number, now: string) =>
      getQsdmBountyMonthlyTop(
        parseQsdmBountyLedger(ledgerJson(tiePayouts(index))),
        [],
        new Date(now)
      );
    expect(
      rows(2, '2026-12-20T00:00:00Z').map(describeQsdmBountyMonthlyPrize)
    ).toEqual([
      'Tied for 1st–2nd: 1,000 + 500 CELL split equally among 2 hunters',
      'Tied for 1st–2nd: 1,000 + 500 CELL split equally among 2 hunters',
      undefined,
    ]);
    expect(
      describeQsdmBountyMonthlyPrize(rows(6, '2026-12-20T00:00:00Z')[0])
    ).toBe(
      'Tied for 1st–3rd: 1,000 + 500 + 250 CELL split equally among 3 hunters'
    );
  });
});

describe('formatting', () => {
  it('shortens addresses as abcd1234…wxyz', () => {
    expect(shortenQsdmAddress(C)).toBe('abcd1234…ef01');
  });

  it('shows whole CELL with thousands separators', () => {
    expect(formatQsdmBountyCell(1000)).toBe('1,000 CELL');
    expect(formatQsdmBountyCell(0)).toBe('0 CELL');
    expect(formatQsdmBountyCell(50000.4)).toBe('50,000 CELL');
  });
});
