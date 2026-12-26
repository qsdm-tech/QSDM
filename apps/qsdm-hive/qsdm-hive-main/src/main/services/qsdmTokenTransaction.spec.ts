/**
 * @jest-environment node
 */
// cspell:ignore Bannerfall
import { spawn } from 'child_process';
import { EventEmitter } from 'events';
import { PassThrough } from 'stream';

import axios from 'axios';

import { assertQsdmCanonicalChainSafety } from './qsdmCanonicalChain';
import {
  fetchQsdmToken,
  submitQsdmTokenTransaction,
} from './qsdmTokenTransaction';
import { isQsdmWalletTransferInProgress } from './qsdmWalletTransfer';

import type { QsdmTokenAction } from './qsdmTokenAction';

jest.mock('axios', () => ({
  get: jest.fn(),
  post: jest.fn(),
  isAxiosError: (error?: { isAxiosError?: boolean }) => !!error?.isAxiosError,
}));
jest.mock('child_process', () => ({ spawn: jest.fn() }));
jest.mock('./qsdmCanonicalChain', () => ({
  assertQsdmCanonicalChainSafety: jest.fn(),
}));

const mockedGet = axios.get as jest.Mock;
const mockedPost = axios.post as jest.Mock;
const mockedSpawn = spawn as jest.Mock;
const mockedSafety = assertQsdmCanonicalChainSafety as jest.Mock;

const originalEnv = process.env;
let timers: jest.SpyInstance;
const API = 'https://api.qsdm.tech/api/v1';
const sender = 'a'.repeat(64);
const token = 'c'.repeat(64);
const txId = (nonce: number) => `qsdm20-${String(nonce).padStart(64, '0')}`;

const action: QsdmTokenAction = {
  action: 'create',
  symbol: 'BANNER',
  name: 'Bannerfall',
  decimals: 8,
  max_supply: '100',
  initial_supply: '10',
  mint: 'issuer',
};

type Signed = {
  sender: string;
  nonce: number;
  fee_dust: number;
  payload: unknown;
};

const mockSigner = (
  line?: (input: Signed) => string,
  exitCode = 0
): Signed[] => {
  const inputs: Signed[] = [];
  mockedSpawn.mockImplementation(() => {
    const child = new EventEmitter() as EventEmitter & Record<string, unknown>;
    const stdin = new PassThrough();
    const stdout = new PassThrough();
    const stderr = new PassThrough();
    Object.assign(child, { stdin, stdout, stderr, kill: jest.fn() });
    const chunks: Buffer[] = [];
    stdin.on('data', (chunk) => chunks.push(Buffer.from(chunk)));
    stdin.on('finish', () => {
      const input = JSON.parse(Buffer.concat(chunks).toString()) as Signed;
      inputs.push(input);
      stdout.write(
        JSON.stringify({ ...input, public_key: 'pk', signature: 'sig' })
      );
      stderr.write(
        line
          ? line(input)
          : `signed QSDM-20 create tx_id=${txId(
              input.nonce
            )} token=${token} sender=${sender} nonce=${
              input.nonce
            } fee_dust=100\r\n`
      );
      setTimeout(() => child.emit('close', exitCode), 0);
    });
    return child;
  });
  return inputs;
};

const mockNonces = (...nonces: number[]) => {
  nonces.forEach((nonce, index) => {
    const answer = { data: { address: sender, nonce, present: true } };
    if (index === nonces.length - 1) mockedGet.mockResolvedValue(answer);
    else mockedGet.mockResolvedValueOnce(answer);
  });
};

const accepted = (nonce: number, mempoolStatus = 'submitted') => ({
  data: {
    tx_id: txId(nonce),
    status: 'accepted',
    mempool_status: mempoolStatus,
  },
});
const refusal = (status: number, message: string) => ({
  isAxiosError: true,
  response: { status, data: { message } },
});
const noAnswer = { isAxiosError: true, message: 'timeout' };

const submit = () =>
  submitQsdmTokenTransaction({ action, expectedSender: sender });

describe('qsdmTokenTransaction', () => {
  beforeEach(() => {
    process.env = {
      ...originalEnv,
      QSDM_TASK_ACTION_SIGNER: 'cli',
      QSDM_TASK_ACTION_SENDER: sender,
      QSDM_TASK_ACTION_PASSPHRASE_FILE: 'pass.txt',
      QSDM_TASK_ACTION_CLI_PATH: 'qsdmcli',
    };
    [mockedGet, mockedPost, mockedSpawn].forEach((mock) => mock.mockReset());
    mockedSafety.mockReset().mockResolvedValue({ safe: true });
    // The waits between attempts take no time here.
    timers = jest.spyOn(global, 'setTimeout').mockImplementation(((
      callback: () => void,
      ms?: number
    ) => {
      if ((ms ?? 0) < 30_000) setImmediate(callback);
      return 0;
    }) as unknown as typeof setTimeout);
  });

  afterEach(() => {
    timers.mockRestore();
    process.env = originalEnv;
  });

  it('signs the approved action with the active wallet and sends it to the producer', async () => {
    const inputs = mockSigner();
    mockNonces(7);
    mockedPost.mockResolvedValue(accepted(7));

    await expect(submit()).resolves.toEqual({
      state: 'sent',
      tx_id: txId(7),
      token,
      sender,
    });
    expect(inputs).toEqual([
      { sender, nonce: 7, fee_dust: 100, payload: action },
    ]);
    expect(mockedSpawn).toHaveBeenCalledWith(
      'qsdmcli',
      [
        'wallet',
        'sign-token-tx',
        '--tx-file',
        '-',
        '--passphrase-file',
        'pass.txt',
      ],
      { windowsHide: true, stdio: ['pipe', 'pipe', 'pipe'] }
    );
    expect(mockedPost).toHaveBeenCalledTimes(1);
    expect(mockedPost).toHaveBeenCalledWith(
      `${API}/qsdm20/submit`,
      {
        sender,
        nonce: 7,
        fee_dust: 100,
        payload: action,
        public_key: 'pk',
        signature: 'sig',
      },
      { timeout: 10_000 }
    );
    expect(isQsdmWalletTransferInProgress()).toBe(false);
  });

  it('refuses when another wallet is active now', async () => {
    mockSigner();
    mockNonces(7);
    await expect(
      submitQsdmTokenTransaction({ action, expectedSender: 'b'.repeat(64) })
    ).rejects.toThrow('The active wallet changed');
    expect(mockedSpawn).not.toHaveBeenCalled();
    expect(mockedPost).not.toHaveBeenCalled();
  });

  it('does not sign while the network is not verified', async () => {
    mockedSafety.mockRejectedValue(new Error('not on the verified network'));
    await expect(submit()).rejects.toThrow('not on the verified network');
    expect(mockedSpawn).not.toHaveBeenCalled();
  });

  it('says that a wallet without CELL cannot pay the fee', async () => {
    mockSigner();
    mockedGet.mockResolvedValue({
      data: { address: sender, nonce: 0, present: false },
    });
    await expect(submit()).rejects.toThrow('has no CELL yet');
    expect(mockedSpawn).not.toHaveBeenCalled();
  });

  it.each([
    ['another wallet', { address: 'b'.repeat(64), nonce: 1, present: true }],
    ['no nonce', { address: sender, present: true }],
  ])('refuses an account answer with %s', async (_what, data) => {
    mockedGet.mockResolvedValue({ data });
    await expect(submit()).rejects.toThrow('could not read this wallet');
    expect(mockedSpawn).not.toHaveBeenCalled();
  });

  it.each([
    [
      'another action',
      (input: Signed) =>
        `signed QSDM-20 burn tx_id=${txId(
          input.nonce
        )} token=${token} sender=${sender} nonce=${input.nonce} fee_dust=100\n`,
    ],
    [
      'another fee',
      (input: Signed) =>
        `signed QSDM-20 create tx_id=${txId(
          input.nonce
        )} token=${token} sender=${sender} nonce=${
          input.nonce
        } fee_dust=1000\n`,
    ],
    ['no line', () => ''],
  ])('sends nothing when the signer reports %s', async (_what, line) => {
    mockSigner(line);
    mockNonces(7);
    await expect(submit()).rejects.toThrow('did not sign the approved');
    expect(mockedPost).not.toHaveBeenCalled();
  });

  it('gives the reason of a refusal, in plain text', async () => {
    mockSigner();
    mockNonces(7);
    mockedPost.mockRejectedValue(refusal(422, 'symbol is\u0007 taken\n'));
    await expect(submit()).rejects.toThrow(
      'The QSDM network did not take it: symbol is taken. Nothing was charged.'
    );
    expect(mockedPost).toHaveBeenCalledTimes(1);
  });

  it('sends the same signed transaction again after no answer', async () => {
    const inputs = mockSigner();
    mockNonces(7);
    mockedPost
      .mockRejectedValueOnce(noAnswer)
      .mockResolvedValueOnce(accepted(7, 'duplicate'));
    await expect(submit()).resolves.toMatchObject({ state: 'sent' });
    expect(inputs).toHaveLength(1);
    expect(mockedPost.mock.calls[0][1]).toBe(mockedPost.mock.calls[1][1]);
  });

  it.each([
    ['a refusal', refusal(422, 'nonce mismatch')],
    ['a taken name', refusal(422, 'a symbol that looks the same exists')],
    ['no answer again', noAnswer],
  ])(
    'leaves it to the receipt after no answer, then %s',
    async (_what, next) => {
      const inputs = mockSigner();
      mockNonces(7);
      mockedPost.mockRejectedValueOnce(noAnswer).mockRejectedValue(next);
      await expect(submit()).resolves.toEqual({
        state: 'unknown',
        tx_id: txId(7),
        token,
        sender,
      });
      expect(inputs).toHaveLength(1);
    }
  );

  it('does not promise that nothing happened after busy answers', async () => {
    mockSigner();
    mockNonces(7);
    mockedPost.mockRejectedValue(refusal(503, 'busy, try again later'));
    await expect(submit()).rejects.toThrow('Check the token or your balance');
    expect(mockedPost).toHaveBeenCalledTimes(3);
  });

  it('waits for the wallet transaction before it and signs with the next nonce', async () => {
    const inputs = mockSigner();
    mockNonces(7, 7, 8);
    mockedPost
      .mockRejectedValueOnce(
        refusal(422, 'sender nonce already pending in mempool')
      )
      .mockResolvedValueOnce(accepted(8));
    await expect(submit()).resolves.toMatchObject({
      state: 'sent',
      tx_id: txId(8),
    });
    expect(inputs.map(({ nonce }) => nonce)).toEqual([7, 8]);
  });

  it('stops after three nonce refusals', async () => {
    const inputs = mockSigner();
    mockNonces(1, 2, 3, 4);
    mockedPost.mockRejectedValue(refusal(422, 'nonce mismatch'));
    await expect(submit()).rejects.toThrow('still going through');
    expect(inputs).toHaveLength(3);
  });

  it('reads a token from the producer and refuses an unknown one', async () => {
    const record = {
      id: token,
      symbol: 'BANNER',
      name: 'Bannerfall',
      decimals: 8,
      issuer: sender,
      mint: 'issuer',
    };
    mockedGet.mockResolvedValueOnce({
      data: { runtime: 'qsdm-native', source: 'chain', token: record },
    });
    await expect(fetchQsdmToken(token)).resolves.toEqual(record);
    expect(mockedGet).toHaveBeenCalledWith(`${API}/qsdm20/tokens/${token}`, {
      timeout: 10_000,
    });
    mockedGet.mockRejectedValueOnce(refusal(404, 'token not found'));
    await expect(fetchQsdmToken(token)).rejects.toThrow(
      'No QSDM-20 token has this ID'
    );
    mockedGet.mockRejectedValueOnce(noAnswer);
    await expect(fetchQsdmToken(token)).rejects.toThrow(
      'could not read this token'
    );
  });
});
