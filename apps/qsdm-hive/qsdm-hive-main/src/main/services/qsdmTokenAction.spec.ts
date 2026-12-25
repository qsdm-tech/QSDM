// cspell:ignore Bannerfall
import {
  describeQsdmTokenAction,
  formatQsdmTokenUnits,
  parseQsdmTokenAction,
  QsdmTokenActionError,
  readQsdmTokenRecord,
} from './qsdmTokenAction';

const token = 'c'.repeat(64);
const wallet = 'a'.repeat(64);
const other = 'b'.repeat(64);
const site = 'https://blackbeard.finance';

const create = {
  action: 'create',
  symbol: 'BANNER',
  name: 'Bannerfall',
  decimals: 8,
  max_supply: '100000000000000000',
  initial_supply: '1000000000000000',
  mint: 'issuer',
};
const record = {
  id: token,
  symbol: 'BANNER',
  name: 'Bannerfall',
  decimals: 8,
  issuer: wallet,
  mint: 'issuer' as const,
};

describe('parseQsdmTokenAction', () => {
  it('reads each QSDM-20 action as it is', () => {
    const actions = [
      create,
      { ...create, mint: 'open', initial_supply: '0', mint_limit: '100' },
      { ...create, mint: 'none', initial_supply: create.max_supply },
      { action: 'transfer', token, to: other, amount: '1' },
      { action: 'mint', token, to: wallet, amount: '5' },
      { action: 'burn', token, amount: '5' },
      { action: 'renounce', token },
    ];
    actions.forEach((action) => {
      expect(parseQsdmTokenAction(action)).toEqual(action);
    });
  });

  it.each([
    ['nothing', undefined],
    ['text', 'create'],
    ['a list', [create]],
    ['no action', { ...create, action: undefined }],
    ['an unknown action', { action: 'approve', token }],
    ['an inherited action name', { action: 'constructor' }],
    ['an extra field', { ...create, note: 'hello' }],
    ['a limit outside open mint', { ...create, mint_limit: '1' }],
    ['open mint without a limit', { ...create, mint: 'open' }],
    ['a lowercase symbol', { ...create, symbol: 'Banner' }],
    ['a long symbol', { ...create, symbol: 'A'.repeat(13) }],
    ['a name with a new line', { ...create, name: 'Banner\nfall' }],
    ['a name ending in a new line', { ...create, name: 'Bannerfall\n' }],
    ['a name with a hidden character', { ...create, name: 'Banner\u200bfall' }],
    ['a name without letters', { ...create, name: '- -' }],
    ['a long name', { ...create, name: 'a'.repeat(49) }],
    ['decimals as text', { ...create, decimals: '8' }],
    ['19 decimals', { ...create, decimals: 19 }],
    ['a number supply', { ...create, max_supply: 1000 }],
    ['a zero supply', { ...create, max_supply: '0', initial_supply: '0' }],
    ['leading zeros', { ...create, initial_supply: '01' }],
    ['too much at launch', { ...create, initial_supply: '100000000000000001' }],
    [
      'a supply over 2^256',
      {
        ...create,
        max_supply:
          '115792089237316195423570985008687907853269984665640564039457584007913129639936',
      },
    ],
    ['a part of a fixed supply', { ...create, mint: 'none' }],
    ['a zero amount', { action: 'burn', token, amount: '0' }],
    ['a short token ID', { action: 'burn', token: 'cc', amount: '1' }],
    [
      'a capital address',
      { action: 'mint', token, to: 'A'.repeat(64), amount: '1' },
    ],
    [
      'the token as receiver',
      { action: 'transfer', token, to: token, amount: '1' },
    ],
    [
      'a transfer without a receiver',
      { action: 'transfer', token, amount: '1' },
    ],
  ])('refuses %s', (_what, value) => {
    expect(() => parseQsdmTokenAction(value)).toThrow(QsdmTokenActionError);
    expect(() => parseQsdmTokenAction(value)).toThrow('Nothing was signed.');
  });
});

describe('formatQsdmTokenUnits', () => {
  it.each([
    ['100', 8, '0.000001'],
    ['100000000000000000', 8, '1,000,000,000'],
    ['123456789', 2, '1,234,567.89'],
    ['1000', 0, '1,000'],
    ['0', 18, '0'],
  ])('shows %s with %s decimals as %s', (units, decimals, shown) => {
    expect(formatQsdmTokenUnits(units, decimals)).toBe(shown);
  });
});

describe('describeQsdmTokenAction', () => {
  it('shows every field of a new token and that it is permanent', () => {
    const shown = describeQsdmTokenAction(
      parseQsdmTokenAction(create),
      undefined,
      site,
      wallet
    );
    expect(shown.message).toBe(`${site} wants to create the token BANNER.`);
    expect(shown.approveLabel).toBe('Create token');
    expect(shown.detail.split('\n')).toEqual([
      'Name: Bannerfall',
      'Symbol: BANNER',
      'Decimals: 8',
      'Maximum supply: 1,000,000,000',
      'This wallet receives now: 10,000,000',
      'Minting: Only this wallet can mint more, up to the maximum',
      'Network fee: 0.000001 CELL (burned)',
      '',
      `Wallet: ${wallet}`,
      '',
      'This wallet becomes the issuer for good. A token cannot be edited or deleted after it is created.',
    ]);
  });

  it('says the limit of an open mint', () => {
    const { detail } = describeQsdmTokenAction(
      parseQsdmTokenAction({
        ...create,
        mint: 'open',
        mint_limit: '100000000000',
      }),
      undefined,
      site,
      wallet
    );
    expect(detail).toContain('Anyone can mint, up to 1,000 each time');
  });

  it('names a token from the chain and shows the full receiver', () => {
    const shown = describeQsdmTokenAction(
      { action: 'transfer', token, to: other, amount: '150000000' },
      record,
      site,
      wallet
    );
    expect(shown.message).toBe(`${site} wants to send 1.5 BANNER.`);
    expect(shown.detail).toContain(`To: ${other}`);
    expect(shown.detail).toContain('Token: Bannerfall (BANNER)');
    expect(shown.detail).toContain(`Token ID: ${token}`);
  });

  it.each([undefined, { ...record, id: other }])(
    'refuses a token it did not read from the chain',
    (read) => {
      expect(() =>
        describeQsdmTokenAction(
          { action: 'renounce', token },
          read,
          site,
          wallet
        )
      ).toThrow('could not read this token');
    }
  );
});

describe('readQsdmTokenRecord', () => {
  const answer = {
    runtime: 'qsdm-native',
    source: 'chain',
    token: { ...record, supply: '1', holders: 1 },
  };
  it('keeps the checked fields only', () => {
    expect(readQsdmTokenRecord(token, answer)).toEqual(record);
  });
  it.each([
    ['another token', { ...answer, token: { ...record, id: other } }],
    ['another source', { ...answer, source: 'cache' }],
    [
      'a name with a new line',
      { ...answer, token: { ...record, name: 'a\nb' } },
    ],
    ['odd decimals', { ...answer, token: { ...record, decimals: 99 } }],
    ['nothing', undefined],
  ])('refuses %s', (_what, body) => {
    expect(readQsdmTokenRecord(token, body)).toBeUndefined();
  });
});
