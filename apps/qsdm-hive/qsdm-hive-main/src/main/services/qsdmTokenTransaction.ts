// Signs one approved QSDM-20 action with the active wallet (qsdmcli wallet
// sign-token-tx) and sends it to the QSDM network.
import { spawn } from 'child_process';

import axios from 'axios';

import { QSDM_CANONICAL_API_URL } from 'config/qsdm';

import { assertQsdmCanonicalChainSafety } from './qsdmCanonicalChain';
import {
  getQsdmTaskActionCliPath,
  getQsdmTaskActionKeystorePath,
  getQsdmTaskActionPassphraseFile,
} from './qsdmTaskActionSigner';
import {
  QSDM_TOKEN_FEE_DUST,
  QsdmTokenActionError,
  readQsdmTokenRecord,
} from './qsdmTokenAction';
import {
  assertActiveWalletSender,
  assertWalletSignerConfigured,
  runInWalletTransferQueue,
} from './qsdmWalletTransfer';

import type { QsdmTokenAction, QsdmTokenRecord } from './qsdmTokenAction';

const SIGNER_TIMEOUT_MS = 30_000;
const REQUEST_TIMEOUT_MS = 10_000;
const SEND_ATTEMPTS = 3;
const RETRY_DELAY_MS = 3_000;
// Another transaction of this wallet is waiting: its block comes within this.
const NONCE_WAIT_MS = 60_000;

export interface QsdmTokenTransactionResult {
  /** `unknown`: no answer came back, so the receipt of tx_id decides. */
  state: 'sent' | 'unknown';
  tx_id: string;
  token: string;
  sender: string;
}

interface SignedTokenTransaction {
  body: Record<string, unknown>;
  txId: string;
  token: string;
}

const delay = (ms: number) =>
  new Promise<void>((resolve) => {
    setTimeout(resolve, ms);
  });

// Token state and token submissions are the block producer's: a Core that only
// follows the chain takes no token transaction. The canonical chain check runs
// before every use of this address.
const tokenApi = (path: string) =>
  `${QSDM_CANONICAL_API_URL.replace(/\/+$/, '')}${path}`;

/** The token an action names, read from the chain. */
export const fetchQsdmToken = async (id: string): Promise<QsdmTokenRecord> => {
  await assertQsdmCanonicalChainSafety({ forceRefresh: true });
  let body: unknown;
  try {
    const response = await axios.get(tokenApi(`/qsdm20/tokens/${id}`), {
      timeout: REQUEST_TIMEOUT_MS,
    });
    body = response.data;
  } catch (error) {
    throw new QsdmTokenActionError(
      axios.isAxiosError(error) && error.response?.status === 404
        ? 'No QSDM-20 token has this ID. Nothing was signed.'
        : 'Hive could not read this token from the QSDM network. Nothing was signed. Try again.'
    );
  }
  const token = readQsdmTokenRecord(id, body);
  if (!token) {
    throw new QsdmTokenActionError(
      'Hive could not read this token from the QSDM network. Nothing was signed. Try again.'
    );
  }
  return token;
};

const fetchAccountNonce = async (sender: string): Promise<number> => {
  let account: { address?: unknown; nonce?: unknown; present?: unknown };
  try {
    const response = await axios.get(
      tokenApi(`/mining/account?address=${encodeURIComponent(sender)}`),
      { timeout: REQUEST_TIMEOUT_MS }
    );
    account = response.data;
  } catch {
    throw new QsdmTokenActionError(
      'Hive could not read this wallet from the QSDM network. Nothing was sent. Try again.'
    );
  }
  if (
    account?.address !== sender ||
    typeof account.nonce !== 'number' ||
    !Number.isSafeInteger(account.nonce) ||
    account.nonce < 0
  ) {
    throw new QsdmTokenActionError(
      'Hive could not read this wallet from the QSDM network. Nothing was sent. Try again.'
    );
  }
  if (account.present !== true) {
    throw new QsdmTokenActionError(
      'This wallet has no CELL yet. Send it a little CELL for the network fee (0.000001 CELL), then try again. Nothing was sent.'
    );
  }
  return account.nonce;
};

// qsdmcli names the transaction it signed on stderr:
// signed QSDM-20 create tx_id=qsdm20-<64 hex> token=<64 hex> sender=...
const SIGNED_LINE =
  /^signed QSDM-20 (\w+) tx_id=(qsdm20-[0-9a-f]{64}) token=([0-9a-f]{64}) sender=([0-9a-f]{64}) nonce=(\d+) fee_dust=(\d+)$/m;

const signWithCli = (
  action: QsdmTokenAction,
  sender: string,
  nonce: number
): Promise<SignedTokenTransaction> => {
  assertWalletSignerConfigured();
  assertActiveWalletSender(sender);
  const args = ['wallet', 'sign-token-tx', '--tx-file', '-'];
  const keystorePath = getQsdmTaskActionKeystorePath();
  if (keystorePath) args.push('--in', keystorePath);
  args.push('--passphrase-file', getQsdmTaskActionPassphraseFile());

  return new Promise((resolve, reject) => {
    const child = spawn(getQsdmTaskActionCliPath(), args, {
      windowsHide: true,
      stdio: ['pipe', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    let settled = false;
    const settle = (finish: () => void) => {
      if (settled) return;
      settled = true;
      clearTimeout(timeout);
      finish();
    };
    const timeout = setTimeout(
      () =>
        settle(() => {
          child.kill();
          reject(new Error('qsdmcli token signing timed out'));
        }),
      SIGNER_TIMEOUT_MS
    );
    child.stdout?.on('data', (chunk) => {
      stdout += chunk.toString();
    });
    child.stderr?.on('data', (chunk) => {
      stderr += chunk.toString();
    });
    child.on('error', (error) => settle(() => reject(error)));
    child.on('close', (code) =>
      settle(() => {
        if (code !== 0) {
          reject(
            new Error(
              `qsdmcli wallet sign-token-tx failed with exit code ${code}: ${stderr.trim()}`
            )
          );
          return;
        }
        const line = SIGNED_LINE.exec(stderr.replace(/\r/g, ''));
        if (
          !line ||
          line[1] !== action.action ||
          line[4] !== sender ||
          line[5] !== String(nonce) ||
          line[6] !== String(QSDM_TOKEN_FEE_DUST) ||
          (action.action !== 'create' && line[3] !== action.token)
        ) {
          reject(new Error('qsdmcli did not sign the approved token action'));
          return;
        }
        try {
          resolve({
            body: JSON.parse(stdout.trim()) as Record<string, unknown>,
            txId: line[2],
            token: line[3],
          });
        } catch (error) {
          reject(error);
        }
      })
    );
    child.stdin?.end(
      JSON.stringify({
        sender,
        nonce,
        fee_dust: QSDM_TOKEN_FEE_DUST,
        payload: action,
      })
    );
  });
};

const refusalText = (data: unknown) => {
  const message = (data as { message?: unknown } | undefined)?.message;
  // Printable ASCII only: this text is shown to the website that asked.
  return typeof message === 'string'
    ? message
        .replace(/[^!-~]+/g, ' ')
        .trim()
        .slice(0, 300)
    : '';
};

type SendAnswer =
  | { kind: 'sent' }
  | { kind: 'unknown' }
  | { kind: 'nonce' }
  | { kind: 'busy' }
  | { kind: 'refused'; text: string };

/**
 * Sends one signed transaction. The same signed body keeps its transaction ID,
 * so sending it again after no answer can never act twice: the network answers
 * "duplicate". Once a send got no answer, a later refusal proves nothing (it is
 * also what a transaction already in a block gets), so the answer is unknown.
 */
const send = async (signed: SignedTokenTransaction): Promise<SendAnswer> => {
  let unanswered = false;
  // A 503 is a paused route or a full queue, and rarely the node's own deadline,
  // after which it may still take the transaction.
  let busy = false;
  for (let attempt = 1; attempt <= SEND_ATTEMPTS; attempt += 1) {
    if (attempt > 1) await delay(RETRY_DELAY_MS);
    try {
      const { data } = await axios.post(
        tokenApi('/qsdm20/submit'),
        signed.body,
        { timeout: REQUEST_TIMEOUT_MS }
      );
      return data?.status === 'accepted' && data.tx_id === signed.txId
        ? { kind: 'sent' }
        : { kind: 'unknown' };
    } catch (error) {
      const response = axios.isAxiosError(error) ? error.response : undefined;
      const status = response?.status ?? 0;
      if (status >= 400 && status < 500 && status !== 429) {
        if (unanswered || busy) return { kind: 'unknown' };
        const text = refusalText(response?.data);
        return /nonce already pending|nonce mismatch/i.test(text)
          ? { kind: 'nonce' }
          : { kind: 'refused', text };
      }
      // A 429 was never read. No answer, or another 5xx, may have been taken.
      if (status === 503) busy = true;
      else if (status !== 429) unanswered = true;
    }
  }
  return { kind: unanswered ? 'unknown' : 'busy' };
};

const waitForNextNonce = async (sender: string, used: number) => {
  const deadline = Date.now() + NONCE_WAIT_MS;
  while (Date.now() < deadline) {
    await delay(RETRY_DELAY_MS);
    const nonce = await fetchAccountNonce(sender);
    if (nonce !== used) return nonce;
  }
  throw new QsdmTokenActionError(
    'Another transaction from this wallet is still waiting for its block. Nothing was sent. Try again in a minute.'
  );
};

const signAndSend = async (
  action: QsdmTokenAction,
  sender: string
): Promise<QsdmTokenTransactionResult> => {
  let nonce = await fetchAccountNonce(sender);
  for (let attempt = 1; ; attempt += 1) {
    const signed = await signWithCli(action, sender, nonce);
    // Checked again after signing, like a CELL send.
    await assertQsdmCanonicalChainSafety({ forceRefresh: true });
    const answer = await send(signed);
    if (answer.kind === 'sent' || answer.kind === 'unknown') {
      return {
        state: answer.kind,
        tx_id: signed.txId,
        token: signed.token,
        sender,
      };
    }
    if (answer.kind === 'refused') {
      throw new QsdmTokenActionError(
        `The QSDM network did not take it${
          answer.text ? `: ${answer.text}` : ''
        }. Nothing was charged.`
      );
    }
    if (answer.kind === 'busy') {
      throw new QsdmTokenActionError(
        'The QSDM network is not taking token transactions right now (paused or busy). Check the token or your balance, then try again later.'
      );
    }
    if (attempt === SEND_ATTEMPTS) {
      throw new QsdmTokenActionError(
        'Other transactions from this wallet are still going through. Nothing was sent. Try again in a minute.'
      );
    }
    // The refused transaction is in no queue, so signing again cannot act twice.
    nonce = await waitForNextNonce(sender, nonce);
  }
};

/**
 * Sends an approved action from the wallet the approval showed, or refuses. It
 * waits its turn behind CELL sends: one wallet's transactions share one nonce.
 */
export const submitQsdmTokenTransaction = ({
  action,
  expectedSender,
}: {
  action: QsdmTokenAction;
  expectedSender: string;
}): Promise<QsdmTokenTransactionResult> =>
  runInWalletTransferQueue(async () => {
    await assertQsdmCanonicalChainSafety({ forceRefresh: true });
    assertWalletSignerConfigured();
    assertActiveWalletSender(expectedSender);
    return signAndSend(action, expectedSender);
  });
