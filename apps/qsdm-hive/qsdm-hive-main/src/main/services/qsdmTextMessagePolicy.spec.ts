/**
 * @jest-environment node
 */

import fs from 'fs';
import path from 'path';

import {
  checkQsdmTextMessage,
  QSDM_TEXT_MESSAGE_REFUSED,
  qsdmTextMessageProblem,
  QsdmTextMessageRefusedError,
} from './qsdmTextMessagePolicy';

type TextMessageVector = {
  name: string;
  text?: string;
  hex?: string;
  expect: string;
  only?: 'ts' | 'go';
};

// Shared with qsdmcli (wallet_signguard_test.go), which applies the same rules.
const VECTORS_PATH = path.resolve(
  __dirname,
  '../../../../../../QSDM/source/cmd/qsdmcli/testdata/text-message-vectors.json'
);

const vectors = (
  JSON.parse(fs.readFileSync(VECTORS_PATH, 'utf8')) as {
    vectors: TextMessageVector[];
  }
).vectors.filter((vector) => vector.only !== 'go');

describe('qsdmTextMessagePolicy', () => {
  it('reads the shared vectors', () => {
    expect(vectors.length).toBeGreaterThanOrEqual(40);
    vectors.forEach((vector) => {
      // Raw bytes (hex) can only reach qsdmcli, never Hive.
      expect(vector.hex).toBeUndefined();
      expect(typeof vector.text).toBe('string');
    });
  });

  it('has exactly 32 UTF-8 bytes only in the digest-length vectors', () => {
    const misfits = vectors
      .filter(
        (vector) =>
          (Buffer.byteLength(vector.text as string, 'utf8') === 32) !==
          (vector.expect === 'digest-length')
      )
      .map((vector) => vector.name);
    expect(misfits).toEqual([]);
  });

  it.each(
    vectors
      .filter((vector) => vector.expect === 'ok')
      .map((vector) => [vector.name, vector.text as string] as const)
  )('signs %s as its exact UTF-8 bytes', (_name, text) => {
    expect(qsdmTextMessageProblem(text)).toBeNull();
    expect(checkQsdmTextMessage(text)).toEqual(Buffer.from(text, 'utf8'));
  });

  it.each(
    vectors
      .filter((vector) => vector.expect !== 'ok')
      .map(
        (vector) => [vector.name, vector.text as string, vector.expect] as const
      )
  )('refuses %s', (_name, text, reason) => {
    expect(qsdmTextMessageProblem(text)).toBe(reason);
    let thrown: unknown;
    try {
      checkQsdmTextMessage(text);
    } catch (error) {
      thrown = error;
    }
    expect(thrown).toBeInstanceOf(QsdmTextMessageRefusedError);
    expect((thrown as QsdmTextMessageRefusedError).reason).toBe(reason);
    expect((thrown as Error).message).toBe(QSDM_TEXT_MESSAGE_REFUSED);
  });

  it('tells the site one plain reason', () => {
    expect(QSDM_TEXT_MESSAGE_REFUSED).toBe(
      'QSDM Hive signs plain text only. It does not sign a message of exactly 32 bytes, text that starts with { or [, text with control or invisible characters, or text that starts with a reserved QSDM prefix. Nothing was signed.'
    );
  });
});
