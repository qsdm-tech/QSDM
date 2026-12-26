import { createHash } from 'crypto';
import http from 'http';

import {
  QSDM_CANONICAL_GENESIS_HASH,
  QSDM_CANONICAL_GENESIS_STATE_ROOT,
} from '../../src/config/qsdm';

import type { AddressInfo } from 'net';

// A local stand-in for api.qsdm.tech and qsdm.tech during the e2e tests.
// It answers the things the tests check (the wallet history, the bug bounty
// ledger and, once a test sets `takesTokens`, token transactions) and 404 for
// everything else, so Hive never reaches the real network. Every request is
// recorded.

export const E2E_HUNTER = 'e2e-hunter';
export const E2E_HUNTER_ADDRESS = 'ab'.repeat(32);
export const E2E_COUNTERPARTY = 'cd'.repeat(32);

export type MockRequest = {
  method: string;
  path: string;
  query: URLSearchParams;
};

export type SubmittedToken = {
  body: {
    sender: string;
    nonce: number;
    fee_dust: number;
    payload: Record<string, unknown>;
    public_key: string;
    signature: string;
  };
  digest: Buffer;
  txId: string;
  token: string;
};

export type MockApi = {
  url: string;
  // Answer as the QSDM network does for a token transaction.
  takesTokens: boolean;
  submittedTokens: SubmittedToken[];
  requests: MockRequest[];
  close: () => Promise<void>;
};

const json = (res: http.ServerResponse, status: number, body: unknown) => {
  const text = JSON.stringify(body);
  res.writeHead(status, {
    'Content-Type': 'application/json',
    'Content-Length': Buffer.byteLength(text),
    'Cache-Control': 'no-store',
  });
  res.end(text);
};

const walletHistory = (address: string, kind: string) => {
  if (kind === 'rewards') {
    return {
      items: [
        {
          tx_id: 'e2e-reward-1',
          kind: 'reward',
          to: address,
          amount: 0.5,
          time: '2026-11-21T08:00:00Z',
          status: 1,
          height: 1200001,
        },
      ],
      next_before: null,
    };
  }
  return {
    items: [
      {
        tx_id: 'e2e-received-1',
        kind: 'receive',
        from: E2E_COUNTERPARTY,
        to: address,
        amount: 12.5,
        fee: 0.001,
        time: '2026-11-20T10:00:00Z',
        status: 1,
        height: 1200000,
      },
      {
        tx_id: 'e2e-sent-1',
        kind: 'send',
        from: address,
        to: E2E_COUNTERPARTY,
        amount: 3,
        fee: 0.001,
        time: '2026-11-19T10:00:00Z',
        status: 1,
        height: 1199000,
      },
    ],
    next_before: null,
  };
};

const bountyLedger = () => ({
  schema: 'qsdm.bounty-ledger.v1',
  updated: '2026-11-20T00:00:00Z',
  wallet: 'ef'.repeat(32),
  pool_cell: 100000,
  monthly_prizes_cell: [1000, 500, 250],
  links: {
    report: 'https://github.com/qsdm-tech/QSDM/security/advisories/new',
    advisories:
      'https://github.com/qsdm-tech/QSDM/security/advisories?state=published',
    rules: 'https://qsdm.tech/security.html',
    page: 'https://qsdm.tech/bounty.html',
  },
  payouts: [
    {
      tx: 'e2e-bounty-1',
      block: 1190000,
      time: '2026-11-15T12:00:00Z',
      address: E2E_HUNTER_ADDRESS,
      amount_cell: 1000,
      kind: 'bounty',
      hunter: E2E_HUNTER,
      advisory: null,
    },
  ],
});

// The public signing rules (QSDM_20.md, "Signature" and "Token id"), written
// here a second time so the test does not trust Hive's or qsdmcli's own result.
const lengthPrefixed = (fields: Array<[string, unknown]>) =>
  createHash('sha256')
    .update(
      fields
        .map(([tag, value]) => {
          const text = String(value ?? '');
          return `|${tag}:${Buffer.byteLength(text)}:${text}`;
        })
        .join('')
    )
    .digest();

const CREATE_FIELDS = [
  'symbol',
  'name',
  'decimals',
  'max_supply',
  'initial_supply',
  'mint',
  'mint_limit',
];

const readSubmittedToken = (body: SubmittedToken['body']): SubmittedToken => {
  const digest = lengthPrefixed([
    ['domain', 'qsdm/token/v1/tx'],
    ['sender', body.sender],
    ['nonce', body.nonce],
    ['fee_dust', body.fee_dust],
    ['action', body.payload.action],
    ...CREATE_FIELDS.map((field): [string, unknown] => [
      field,
      body.payload[field],
    ]),
  ]);
  return {
    body,
    digest,
    txId: `qsdm20-${digest.toString('hex')}`,
    token: lengthPrefixed([
      ['domain', 'qsdm/token/v1/id'],
      ['creator', body.sender],
      ['nonce', body.nonce],
    ]).toString('hex'),
  };
};

const TIP = 1500000;
const chainBlock = (height: number) =>
  height === 0
    ? {
        height,
        hash: QSDM_CANONICAL_GENESIS_HASH,
        state_root: QSDM_CANONICAL_GENESIS_STATE_ROOT,
      }
    : { height, hash: 'e2'.repeat(32), state_root: 'e3'.repeat(32) };

const tokenNetworkAnswer = (url: URL): unknown => {
  if (url.pathname === '/api/v1/status') return { chain_tip: TIP, peers: 1 };
  if (url.pathname === '/api/v1/chain/blocks') {
    return { blocks: [chainBlock(Number(url.searchParams.get('from')))] };
  }
  if (url.pathname === '/api/v1/mining/account') {
    const address = url.searchParams.get('address');
    return { address, balance: 1, nonce: 4, present: true };
  }
  return undefined;
};

export const startMockApi = async (): Promise<MockApi> => {
  const requests: MockRequest[] = [];
  const submittedTokens: SubmittedToken[] = [];
  const network = { takesTokens: false };
  const server = http.createServer((req, res) => {
    const url = new URL(req.url || '/', 'http://127.0.0.1');
    requests.push({
      method: req.method || 'GET',
      path: url.pathname,
      query: url.searchParams,
    });
    if (url.pathname.endsWith('/wallet/history')) {
      const address = (url.searchParams.get('address') || '').toLowerCase();
      json(
        res,
        200,
        walletHistory(address, url.searchParams.get('kind') || 'transfers')
      );
      return;
    }
    if (url.pathname === '/bounty/payouts.json') {
      json(res, 200, bountyLedger());
      return;
    }
    if (network.takesTokens) {
      if (url.pathname === '/api/v1/qsdm20/submit' && req.method === 'POST') {
        const chunks: Buffer[] = [];
        req.on('data', (chunk: Buffer) => chunks.push(chunk));
        req.on('end', () => {
          const signed = readSubmittedToken(
            JSON.parse(
              Buffer.concat(chunks).toString('utf8')
            ) as SubmittedToken['body']
          );
          submittedTokens.push(signed);
          json(res, 200, {
            tx_id: signed.txId,
            action: signed.body.payload.action,
            sender: signed.body.sender,
            nonce: signed.body.nonce,
            token: signed.token,
            status: 'accepted',
            mempool_status: 'submitted',
          });
        });
        return;
      }
      const answer = tokenNetworkAnswer(url);
      if (answer) {
        json(res, 200, answer);
        return;
      }
    }
    json(res, 404, { error: 'not served by the e2e mock' });
  });
  await new Promise<void>((resolve) => {
    server.listen(0, '127.0.0.1', resolve);
  });
  const { port } = server.address() as AddressInfo;
  return {
    url: `http://127.0.0.1:${port}`,
    requests,
    submittedTokens,
    get takesTokens() {
      return network.takesTokens;
    },
    set takesTokens(on: boolean) {
      network.takesTokens = on;
    },
    close: () =>
      new Promise<void>((resolve) => {
        server.closeAllConnections?.();
        server.close(() => resolve());
      }),
  };
};
