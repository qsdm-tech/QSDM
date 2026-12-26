import { spawnSync } from 'child_process';
import fs from 'fs';
import path from 'path';

import { expect, test } from '@playwright/test';

import { QSDM_TEXT_MESSAGE_REFUSED } from '../src/main/services/qsdmTextMessagePolicy';

import {
  APP_DIR,
  evaluateMain,
  goTo,
  Hive,
  launchHive,
  setUpProfile,
  unlock,
} from './support/hive';
import { E2E_COUNTERPARTY, MockApi, startMockApi } from './support/mockApi';

import type { ElectronApplication, Page } from '@playwright/test';

// Website wallet requests, end to end, in one fresh profile: the real main
// process, its wallet provider (the local service the browser extension
// talks to) and the bundled qsdmcli. A local test site connects and asks Hive
// to sign messages and to send CELL; the QSDM Account sign-in is signed and
// checked with `qsdmcli wallet verify`; a QSDM-20 token is created after one
// approval; a qsdm-hive://sign-message link does nothing. The test answers every approval window itself and records it.
// Each step leaves a screenshot in the test's output folder (or in
// QSDM_HIVE_E2E_SHOTS when it is set).
test.describe.configure({ mode: 'serial' });

// A throwaway passphrase for a throwaway test wallet; not a secret.
const WALLET_PASSPHRASE = 'test-only-e2e-provider-passphrase';
const PROVIDER_VERSION = 'qsdm-hive-wallet-provider/v1';
const ACCOUNT_SITE = 'https://qsdm.tech';
// The vectors that Hive's and qsdmcli's tests share.
// cspell:ignore testdata
const VECTORS_FILE = path.resolve(
  APP_DIR,
  '..',
  '..',
  '..',
  'QSDM',
  'source',
  'cmd',
  'qsdmcli',
  'testdata',
  'text-message-vectors.json'
);

type TextVector = {
  name: string;
  text?: string;
  hex?: string;
  expect: string;
  only?: string;
};
type ProviderReply = {
  id?: string;
  ok: boolean;
  result?: unknown;
  error?: string;
};
type SignedMessage = { address: string; public_key: string; signature: string };
type DialogRecord = { title: string; message: string; detail: string };
type MainRecords = {
  dialogs: DialogRecord[];
  opened: string[];
  answer: number;
};

let api: MockApi;
let hive: Hive;
let page: Page;
let broker: { port: number; token: string };
let site: string;
let address: string;
let requestCount = 0;
let shotIndex = 0;
const pageErrors: string[] = [];

const shot = async (name: string, outputDir: string) => {
  shotIndex += 1;
  const dir = process.env.QSDM_HIVE_E2E_SHOTS || outputDir;
  fs.mkdirSync(dir, { recursive: true });
  const file = path.join(
    dir,
    `provider-${String(shotIndex).padStart(2, '0')}-${name}.png`
  );
  await page.screenshot({ path: file });
  return file;
};

const hashRoute = (p: Page) => new URL(p.url()).hash.replace(/^#/, '');

// In the main process, every dialog.showMessageBox call is recorded and
// answered with the button the test chose (0 approves, 1 rejects), and
// shell.openExternal only records its URL.
const recordMainProcess = (app: ElectronApplication) =>
  evaluateMain(app, ({ dialog, shell }) => {
    const host = globalThis as unknown as { qsdmHiveE2E?: MainRecords };
    if (host.qsdmHiveE2E) return;
    const records: MainRecords = { dialogs: [], opened: [], answer: 1 };
    host.qsdmHiveE2E = records;
    const showMessageBox = async (...args: unknown[]) => {
      const options = (
        args.length > 1 ? args[1] : args[0]
      ) as Partial<DialogRecord>;
      records.dialogs.push({
        title: options.title || '',
        message: options.message || '',
        detail: options.detail || '',
      });
      return { response: records.answer, checkboxChecked: false };
    };
    const openExternal = async (url: string) => {
      records.opened.push(url);
    };
    Object.assign(dialog, { showMessageBox });
    Object.assign(shell, { openExternal });
  });

const answerApprovals = (app: ElectronApplication, approve: boolean) =>
  approve
    ? evaluateMain(app, () => {
        const host = globalThis as unknown as { qsdmHiveE2E: MainRecords };
        host.qsdmHiveE2E.answer = 0;
      })
    : evaluateMain(app, () => {
        const host = globalThis as unknown as { qsdmHiveE2E: MainRecords };
        host.qsdmHiveE2E.answer = 1;
      });

const mainRecords = (app: ElectronApplication) =>
  evaluateMain<MainRecords>(app, () => {
    const host = globalThis as unknown as { qsdmHiveE2E: MainRecords };
    return JSON.parse(JSON.stringify(host.qsdmHiveE2E));
  });

// What the main process recorded since `before`.
const recordedSince = async (before: MainRecords) => {
  const now = await mainRecords(hive.app);
  return {
    dialogs: now.dialogs.slice(before.dialogs.length),
    opened: now.opened.slice(before.opened.length),
  };
};

// A request as the browser extension's native host sends it.
const providerRequest = async (
  origin: string,
  method: string,
  params?: Record<string, unknown>
): Promise<ProviderReply> => {
  requestCount += 1;
  const response = await fetch(`http://127.0.0.1:${broker.port}/v1/request`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${broker.token}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      version: PROVIDER_VERSION,
      id: `e2e-${requestCount}`,
      origin,
      method,
      params,
    }),
  });
  return (await response.json()) as ProviderReply;
};

const signerReady = async () => {
  const reply = await providerRequest(site, 'qsdm_getWalletInfo');
  return (reply.result as { ready?: boolean } | undefined)?.ready === true;
};

// One refused row per rule. The provider trims a message before the rules
// see it, so only rows that trimming leaves unchanged are used.
const refusedRows = () => {
  const { vectors } = JSON.parse(fs.readFileSync(VECTORS_FILE, 'utf8')) as {
    vectors: TextVector[];
  };
  const reasons = new Set<string>();
  const rows = new Map<string, TextVector>();
  for (const row of vectors) {
    if (row.expect !== 'ok' && row.expect !== 'empty' && row.only !== 'go') {
      reasons.add(row.expect);
      const { text } = row;
      if (typeof text === 'string' && text === text.trim()) {
        if (!rows.has(row.expect)) rows.set(row.expect, row);
      }
    }
  }
  return { reasons: [...reasons].sort(), rows: [...rows.values()] };
};

const qsdmCliPath = () =>
  path.join(
    APP_DIR,
    'native',
    process.platform === 'win32' ? 'win' : process.platform,
    'x64',
    process.platform === 'win32' ? 'qsdmcli.exe' : 'qsdmcli'
  );

const verifySignature = (
  signed: { public_key: string; signature: string },
  message: Buffer
) => {
  const dir = fs.mkdtempSync(path.join(hive.profileDir, 'verify-'));
  const publicKeyFile = path.join(dir, 'public-key.hex');
  const signatureFile = path.join(dir, 'signature.hex');
  fs.writeFileSync(publicKeyFile, signed.public_key);
  fs.writeFileSync(signatureFile, signed.signature);
  return spawnSync(
    qsdmCliPath(),
    [
      'wallet',
      'verify',
      '--public-key-file',
      publicKeyFile,
      '--signature-file',
      signatureFile,
      '--message-file',
      '-',
    ],
    { input: message, encoding: 'utf8', timeout: 60_000, windowsHide: true }
  );
};

type TokenAnswer = {
  request_id: string;
  state: string;
  tx_id?: string;
  token?: string;
  sender?: string;
  error?: string;
};

const TOKEN_PAYLOAD = {
  action: 'create',
  symbol: 'TEST',
  name: 'Test Coin',
  decimals: 8,
  max_supply: '100000000000000000',
  initial_supply: '1000000000000000',
  mint: 'issuer',
};

// Asks for a token as a website does and follows it until it is settled.
const createToken = async () => {
  const started = await providerRequest(site, 'qsdm_sendTokenTransaction', {
    payload: TOKEN_PAYLOAD,
  });
  expect(started.error).toBeUndefined();
  let answer = started.result as TokenAnswer;
  for (let i = 0; i < 20; i += 1) {
    if (answer.state !== 'waiting' && answer.state !== 'sending') break;
    const status = await providerRequest(site, 'qsdm_tokenTransactionStatus', {
      request_id: answer.request_id,
      state: answer.state,
    });
    expect(status.error).toBeUndefined();
    answer = status.result as TokenAnswer;
  }
  return answer;
};

test.beforeAll(async () => {
  api = await startMockApi();
  site = api.url;
  hive = await launchHive(api);
  page = hive.page;
  // cspell:ignore pageerror
  page.on('pageerror', (error) => pageErrors.push(error.message));
});

test.afterAll(async () => {
  await hive?.close();
  await api?.close();
});

// Playwright needs the destructuring pattern; no fixture is used here.
// eslint-disable-next-line no-empty-pattern
test.afterEach(async ({}, testInfo) => {
  if (testInfo.status !== testInfo.expectedStatus && page) {
    await testInfo.attach('screen', {
      body: await page.screenshot().catch(() => Buffer.from('')),
      contentType: 'image/png',
    });
  }
});

test('wallet: a Hive profile and a new CELL wallet', async () => {
  await setUpProfile(page);
  await unlock(page);
  await goTo(page, '/settings/wallet');
  await page
    .getByRole('button', { name: 'Create New Wallet', exact: true })
    .click();
  await page.locator('#qsdm-new-passphrase').fill(WALLET_PASSPHRASE);
  await page.locator('#qsdm-confirm-passphrase').fill(WALLET_PASSPHRASE);
  await page
    .getByRole('button', { name: 'Create Wallet', exact: true })
    .click();
  await expect(
    page.getByText('Write down these 24 QSDM Recovery Words')
  ).toBeVisible({ timeout: 90_000 });
  await page
    .getByRole('button', { name: 'I Saved These Words', exact: true })
    .click();
  await expect(page.getByText('Active', { exact: true }).first()).toBeVisible();

  await recordMainProcess(hive.app);
  const appData = await evaluateMain<string>(hive.app, ({ app }) =>
    app.getPath('appData')
  );
  const brokerFile = path.join(
    appData,
    'QSDM-Hive',
    'wallet-provider',
    'broker.json'
  );
  const { port, token } = JSON.parse(fs.readFileSync(brokerFile, 'utf8')) as {
    port: number;
    token: string;
  };
  broker = { port, token };
  await expect.poll(signerReady, { timeout: 30_000 }).toBe(true);
  await shot('wallet-ready', test.info().outputDir);
});

test('connect: the test site gets the wallet address after the approval', async () => {
  await answerApprovals(hive.app, true);
  const before = await mainRecords(hive.app);
  const reply = await providerRequest(site, 'qsdm_requestAccounts');
  expect(reply.ok).toBe(true);
  [address] = reply.result as string[];
  expect(address).toMatch(/^[0-9a-f]{64}$/);
  const { dialogs } = await recordedSince(before);
  expect(dialogs.map((dialog) => dialog.title)).toEqual([
    'Connect QSDM wallet',
  ]);
});

test('website messages: text Hive does not sign gets the refusal and no approval window', async () => {
  // Approvals would be accepted: a message that reached one would be signed.
  await answerApprovals(hive.app, true);
  const before = await mainRecords(hive.app);
  const { reasons, rows } = refusedRows();
  expect(rows.map((row) => row.expect).sort()).toEqual(reasons);
  for (const row of rows) {
    const reply = await providerRequest(site, 'qsdm_signMessage', {
      message: row.text,
    });
    expect(reply, row.name).toEqual({
      ok: false,
      error: QSDM_TEXT_MESSAGE_REFUSED,
    });
  }
  const { dialogs, opened } = await recordedSince(before);
  expect(dialogs).toEqual([]);
  expect(opened).toEqual([]);
  await shot('refused-messages', test.info().outputDir);
});

test('website CELL send: the approval window still opens', async () => {
  await answerApprovals(hive.app, false);
  const before = await mainRecords(hive.app);
  const reply = await providerRequest(site, 'qsdm_sendTransaction', {
    recipient: E2E_COUNTERPARTY,
    amount: 1.25,
  });
  expect(reply).toEqual({
    ok: false,
    error: 'The QSDM wallet request was rejected',
  });
  const { dialogs } = await recordedSince(before);
  expect(dialogs).toEqual([
    {
      title: 'Send CELL',
      message: `${site} wants to send 1.25 CELL.`,
      detail: `From: ${address}\nTo: ${E2E_COUNTERPARTY}\nAmount: 1.25 CELL`,
    },
  ]);
});

test('website token: a rejected creation signs and sends nothing', async () => {
  api.takesTokens = true;
  await answerApprovals(hive.app, false);
  const before = await mainRecords(hive.app);
  const answer = await createToken();
  expect(answer).toMatchObject({
    state: 'rejected',
    error: 'The QSDM wallet request was rejected',
  });
  expect(api.submittedTokens).toEqual([]);
  const { dialogs } = await recordedSince(before);
  expect(dialogs).toEqual([
    {
      title: 'Create token',
      message: `${site} wants to create the token TEST.`,
      detail: [
        'Name: Test Coin',
        'Symbol: TEST',
        'Decimals: 8',
        'Maximum supply: 1,000,000,000',
        'This wallet receives now: 10,000,000',
        'Minting: Only this wallet can mint more, up to the maximum',
        'Network fee: 0.000001 CELL (burned)',
        '',
        `Wallet: ${address}`,
        '',
        'This wallet becomes the issuer for good. A token cannot be edited or deleted after it is created.',
      ].join('\n'),
    },
  ]);
});

test('website token: one approval signs and sends exactly what was shown', async () => {
  api.takesTokens = true;
  await answerApprovals(hive.app, true);
  const before = await mainRecords(hive.app);
  const answer = await createToken();
  expect(answer.error).toBeUndefined();
  expect(api.submittedTokens).toHaveLength(1);
  const [sent] = api.submittedTokens;
  expect(sent.body).toMatchObject({ sender: address, nonce: 4, fee_dust: 100 });
  expect(sent.body.payload).toEqual(TOKEN_PAYLOAD);
  expect(answer).toMatchObject({
    state: 'sent',
    tx_id: sent.txId,
    token: sent.token,
    sender: address,
  });
  const verified = verifySignature(sent.body, sent.digest);
  expect(verified.status, verified.stderr).toBe(0);
  expect(verified.stdout).toContain('OK: ML-DSA-87 signature verified');
  const { dialogs } = await recordedSince(before);
  expect(dialogs.map((dialog) => dialog.title)).toEqual(['Create token']);
  await shot('create-token', test.info().outputDir);
  api.takesTokens = false;
});

test('website messages: the QSDM Account sign-in is signed after its approval', async () => {
  await answerApprovals(hive.app, true);
  const before = await mainRecords(hive.app);
  const connected = await providerRequest(ACCOUNT_SITE, 'qsdm_requestAccounts');
  expect(connected.ok).toBe(true);
  expect(connected.result).toEqual([address]);

  const message = [
    'QSDM Account wallet sign-in',
    'Version: 1',
    'Purpose: Open or create a QSDM Account profile',
    `Origin: ${ACCOUNT_SITE}`,
    `Address: ${address}`,
    'Challenge: e2e-challenge-1',
    'Expires: 2030-01-01T00:00:00Z',
    'This signature does not authorize a transfer or restore previous account identities.',
  ].join('\n');
  const reply = await providerRequest(ACCOUNT_SITE, 'qsdm_signMessage', {
    message,
  });
  expect(reply.error).toBeUndefined();
  expect(reply.ok).toBe(true);
  const signed = reply.result as SignedMessage;
  expect(signed.address).toBe(address);

  const { dialogs } = await recordedSince(before);
  expect(dialogs.map((dialog) => dialog.title)).toEqual([
    'Connect QSDM wallet',
    'Sign in to QSDM Account',
  ]);
  expect(dialogs[1].detail).toContain(message);

  // The signature is over exactly the bytes of the message that was shown.
  const verified = verifySignature(signed, Buffer.from(message, 'utf8'));
  expect(verified.status, verified.stderr).toBe(0);
  expect(verified.stdout).toContain('OK: ML-DSA-87 signature verified');
  await shot('account-sign-in', test.info().outputDir);
});

test('links: qsdm-hive://sign-message does nothing', async () => {
  // Approvals would be accepted: a link that reached one would be signed.
  await answerApprovals(hive.app, true);
  await goTo(page, '/my-node');
  await page.waitForURL(/#\/my-node/);
  await page.waitForTimeout(1000);
  const before = await mainRecords(hive.app);
  await evaluateMain(hive.app, ({ app }) => {
    app.emit('second-instance', {}, [
      'qsdm-hive',
      'qsdm-hive://sign-message?data=hello&callback=https://example.com/callback',
      // Read after the link above, so the route change shows both were read.
      'qsdm-hive://open?route=/settings/help',
    ]);
  });
  await expect
    .poll(() => hashRoute(page), { timeout: 30_000 })
    .toBe('/settings/help');
  await page.waitForTimeout(1500);
  const { dialogs, opened } = await recordedSince(before);
  expect(dialogs).toEqual([]);
  expect(opened).toEqual([]);
  await shot('sign-message-link', test.info().outputDir);
});

test('no page errors during the wallet requests', async () => {
  expect(pageErrors).toEqual([]);
});
