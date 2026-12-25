// QSDM-20 token actions a website may ask Hive to sign (QSDM/docs/docs/QSDM_20.md).
//
// Hive reads every field itself: an action with a missing, extra or malformed
// field is refused before any prompt, and the approval window shows the fields
// that will be signed, never a text the website supplies. The network checks
// the same rules again, and those that need the chain (a taken name, a balance).

export const QSDM_TOKEN_FEE_DUST = 100;

// 2^256 - 1
const MAX_UNITS = BigInt(
  '115792089237316195423570985008687907853269984665640564039457584007913129639935'
);
const HEX_64 = /^[0-9a-f]{64}$/;
const SYMBOL = /^[A-Z0-9]{1,12}$/;
const NAME = /^[A-Za-z0-9 .\-&']{1,48}$/;
const UNITS = /^(0|[1-9]\d{0,77})$/;

export type QsdmTokenMintMode = 'none' | 'issuer' | 'open';

export interface QsdmTokenCreate {
  action: 'create';
  symbol: string;
  name: string;
  decimals: number;
  max_supply: string;
  initial_supply: string;
  mint: QsdmTokenMintMode;
  mint_limit?: string;
}

export type QsdmTokenHolderAction =
  | { action: 'transfer' | 'mint'; token: string; to: string; amount: string }
  | { action: 'burn'; token: string; amount: string }
  | { action: 'renounce'; token: string };

export type QsdmTokenAction = QsdmTokenCreate | QsdmTokenHolderAction;

/** What Hive read from the chain about the token an action names. */
export interface QsdmTokenRecord {
  id: string;
  symbol: string;
  name: string;
  decimals: number;
  issuer: string;
  mint: QsdmTokenMintMode;
}

/** A refusal whose text may be shown to the website that asked. */
export class QsdmTokenActionError extends Error {}

const refuse = (text: string): never => {
  throw new QsdmTokenActionError(`${text} Nothing was signed.`);
};

const FIELDS: Record<QsdmTokenAction['action'], string[]> = {
  create: [
    'symbol',
    'name',
    'decimals',
    'max_supply',
    'initial_supply',
    'mint',
  ],
  transfer: ['token', 'to', 'amount'],
  mint: ['token', 'to', 'amount'],
  burn: ['token', 'amount'],
  renounce: ['token'],
};

const readUnits = (value: unknown, field: string, allowZero = false) => {
  if (
    typeof value !== 'string' ||
    !UNITS.test(value) ||
    BigInt(value) > MAX_UNITS ||
    (!allowZero && value === '0')
  ) {
    return refuse(`The token request has an invalid ${field}.`);
  }
  return value;
};

const readHex = (value: unknown, field: string) =>
  typeof value === 'string' && HEX_64.test(value)
    ? value
    : refuse(`The token request has an invalid ${field}.`);

const readCreate = (fields: Record<string, unknown>): QsdmTokenCreate => {
  const { symbol, name, decimals, mint } = fields;
  if (typeof symbol !== 'string' || !SYMBOL.test(symbol)) {
    return refuse('A token symbol is 1 to 12 characters, A-Z and 0-9.');
  }
  if (
    typeof name !== 'string' ||
    !NAME.test(name) ||
    !/[A-Za-z0-9]/.test(name)
  ) {
    return refuse(
      "A token name is 1 to 48 characters: A-Z, a-z, 0-9, spaces and . - & '"
    );
  }
  if (
    typeof decimals !== 'number' ||
    !Number.isInteger(decimals) ||
    decimals < 0 ||
    decimals > 18
  ) {
    return refuse('Token decimals are a whole number from 0 to 18.');
  }
  if (mint !== 'none' && mint !== 'issuer' && mint !== 'open') {
    return refuse('The token request has an invalid minting mode.');
  }
  const maxSupply = readUnits(fields.max_supply, 'maximum supply');
  const initialSupply = readUnits(
    fields.initial_supply,
    'initial supply',
    mint !== 'none'
  );
  if (BigInt(initialSupply) > BigInt(maxSupply)) {
    return refuse('The initial supply is larger than the maximum supply.');
  }
  if (mint === 'none' && initialSupply !== maxSupply) {
    return refuse('A fixed supply must be created in full.');
  }
  return {
    action: 'create',
    symbol,
    name,
    decimals,
    max_supply: maxSupply,
    initial_supply: initialSupply,
    mint,
    ...(mint === 'open'
      ? { mint_limit: readUnits(fields.mint_limit, 'limit per mint') }
      : {}),
  };
};

/** The action a website asked for, field by field, or a QsdmTokenActionError. */
export const parseQsdmTokenAction = (value: unknown): QsdmTokenAction => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return refuse('The token request is not a QSDM-20 action.');
  }
  const fields = value as Record<string, unknown>;
  const { action } = fields;
  if (
    typeof action !== 'string' ||
    !Object.prototype.hasOwnProperty.call(FIELDS, action)
  ) {
    return refuse('The token request is not a QSDM-20 action.');
  }
  const kind = action as QsdmTokenAction['action'];
  const allowed = new Set(['action', ...FIELDS[kind]]);
  if (kind === 'create' && fields.mint === 'open') allowed.add('mint_limit');
  if (Object.keys(fields).some((field) => !allowed.has(field))) {
    return refuse('The token request has a field QSDM-20 does not have.');
  }
  if (kind === 'create') return readCreate(fields);
  const token = readHex(fields.token, 'token ID');
  if (kind === 'renounce') return { action: kind, token };
  const amount = readUnits(fields.amount, 'amount');
  if (kind === 'burn') return { action: kind, token, amount };
  const to = readHex(fields.to, 'receiving address');
  if (to === token) {
    return refuse('The receiving address is the token ID, not a wallet.');
  }
  return { action: kind, token, to, amount };
};

/** The token record of GET /qsdm20/tokens/{id}, checked, or undefined. */
export const readQsdmTokenRecord = (
  id: string,
  body: unknown
): QsdmTokenRecord | undefined => {
  const answer = body as
    | { runtime?: unknown; source?: unknown; token?: Record<string, unknown> }
    | undefined;
  const token = answer?.token;
  if (
    answer?.runtime !== 'qsdm-native' ||
    answer.source !== 'chain' ||
    token?.id !== id ||
    typeof token.symbol !== 'string' ||
    !SYMBOL.test(token.symbol) ||
    typeof token.name !== 'string' ||
    !NAME.test(token.name) ||
    typeof token.decimals !== 'number' ||
    !Number.isInteger(token.decimals) ||
    token.decimals < 0 ||
    token.decimals > 18 ||
    typeof token.issuer !== 'string' ||
    !HEX_64.test(token.issuer) ||
    (token.mint !== 'none' && token.mint !== 'issuer' && token.mint !== 'open')
  ) {
    return undefined;
  }
  return {
    id,
    symbol: token.symbol,
    name: token.name,
    decimals: token.decimals,
    issuer: token.issuer,
    mint: token.mint,
  };
};

/** Base units as a display amount with grouped digits: ("150", 2) -> "1.5". */
export const formatQsdmTokenUnits = (units: string, decimals: number) => {
  const padded = units.padStart(decimals + 1, '0');
  const whole = decimals ? padded.slice(0, -decimals) : padded;
  const fraction = decimals ? padded.slice(-decimals).replace(/0+$/, '') : '';
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  return fraction ? `${grouped}.${fraction}` : grouped;
};

const FEE_LINE = `Network fee: ${formatQsdmTokenUnits(
  String(QSDM_TOKEN_FEE_DUST),
  8
)} CELL (burned)`;

const describeCreate = (
  action: QsdmTokenCreate,
  origin: string,
  address: string
) => {
  const units = (value: string) => formatQsdmTokenUnits(value, action.decimals);
  const minting = {
    none: 'Fixed supply: nobody can ever mint more',
    issuer: 'Only this wallet can mint more, up to the maximum',
    open: `Anyone can mint, up to ${units(
      action.mint_limit || '0'
    )} each time, until the maximum`,
  }[action.mint];
  return {
    title: 'Create token',
    message: `${origin} wants to create the token ${action.symbol}.`,
    detail: [
      `Name: ${action.name}`,
      `Symbol: ${action.symbol}`,
      `Decimals: ${action.decimals}`,
      `Maximum supply: ${units(action.max_supply)}`,
      `This wallet receives now: ${units(action.initial_supply)}`,
      `Minting: ${minting}`,
      FEE_LINE,
      '',
      `Wallet: ${address}`,
      '',
      'This wallet becomes the issuer for good. A token cannot be edited or deleted after it is created.',
    ].join('\n'),
    approveLabel: 'Create token',
  };
};

/**
 * The approval window's words. `token` is what Hive read from the chain, so a
 * website cannot name another token than the one its request acts on.
 */
export const describeQsdmTokenAction = (
  action: QsdmTokenAction,
  token: QsdmTokenRecord | undefined,
  origin: string,
  address: string
) => {
  if (action.action === 'create') {
    return describeCreate(action, origin, address);
  }
  if (!token || token.id !== action.token) {
    return refuse('Hive could not read this token from the QSDM network.');
  }
  const about = [
    `Token: ${token.name} (${token.symbol})`,
    `Token ID: ${token.id}`,
    FEE_LINE,
    '',
    `Wallet: ${address}`,
  ];
  if (action.action === 'renounce') {
    return {
      title: 'Close minting for good',
      message: `${origin} wants to close minting of ${token.symbol} for good.`,
      detail: [...about, '', 'Nobody can mint this token again.'].join('\n'),
      approveLabel: 'Close minting',
    };
  }
  const amount = `${formatQsdmTokenUnits(action.amount, token.decimals)} ${
    token.symbol
  }`;
  if (action.action === 'burn') {
    return {
      title: 'Burn tokens',
      message: `${origin} wants to destroy ${amount}.`,
      detail: [
        `Amount: ${amount}`,
        ...about,
        '',
        'Burned tokens are gone for good.',
      ].join('\n'),
      approveLabel: 'Burn tokens',
    };
  }
  const send = action.action === 'transfer';
  return {
    title: send ? 'Send tokens' : 'Mint tokens',
    message: `${origin} wants to ${send ? 'send' : 'mint'} ${amount}.`,
    detail: [
      `Amount: ${amount}`,
      `To: ${action.to}${action.to === address ? ' (this wallet)' : ''}`,
      ...about,
      ...(send ? ['', 'Sent tokens cannot be called back.'] : []),
    ].join('\n'),
    approveLabel: send ? 'Send tokens' : 'Mint tokens',
  };
};
