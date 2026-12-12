/**
 * Text a website, a link or a remote server asks Hive to sign (rules
 * qsdm-text-v1).
 *
 * Hive signs such text only when it is plain text: not exactly 32 bytes, not
 * JSON, no control or invisible characters, and no reserved QSDM prefix. What
 * the approval shows is then what gets signed.
 *
 * Twin: QSDM/source/cmd/qsdmcli/wallet_signguard.go (textMessageProblem).
 * Vectors: QSDM/source/cmd/qsdmcli/testdata/text-message-vectors.json. Change
 * the vectors first, then both rule sets.
 */

export type QsdmTextRefusal =
  | 'empty'
  | 'not-utf8'
  | 'digest-length'
  | 'replacement-character'
  | 'control-character'
  | 'invisible-character'
  | 'json'
  | 'reserved-prefix';

export const QSDM_TEXT_MESSAGE_REFUSED =
  'QSDM Hive signs plain text only. It does not sign a message of exactly 32 bytes, text that starts with { or [, text with control or invisible characters, or text that starts with a reserved QSDM prefix. Nothing was signed.';

export class QsdmTextMessageRefusedError extends Error {
  constructor(readonly reason: QsdmTextRefusal) {
    super(QSDM_TEXT_MESSAGE_REFUSED);
    this.name = 'QsdmTextMessageRefusedError';
  }
}

// Code points that show as nothing, or change how the text around them is
// shown. U+FE0E and U+FE0F (text and emoji presentation) stay allowed.
const INVISIBLE: ReadonlyArray<readonly [number, number]> = [
  [0x00ad, 0x00ad],
  [0x034f, 0x034f],
  [0x061c, 0x061c],
  [0x115f, 0x1160],
  [0x17b4, 0x17b5],
  [0x180b, 0x180f],
  [0x200b, 0x200f],
  [0x2028, 0x202e],
  [0x2060, 0x206f],
  [0x3164, 0x3164],
  [0xfe00, 0xfe0d],
  [0xfeff, 0xfeff],
  [0xffa0, 0xffa0],
  [0xfff0, 0xfffc],
  [0x1bca0, 0x1bca3],
  [0x1d173, 0x1d17a],
  [0xe0000, 0xe0fff],
];

// The listed ranges and the noncharacters (U+FDD0-U+FDEF and every code
// point whose low 16 bits are FFFE or FFFF).
const isInvisible = (codePoint: number) =>
  INVISIBLE.some(([low, high]) => codePoint >= low && codePoint <= high) ||
  (codePoint >= 0xfdd0 && codePoint <= 0xfdef) ||
  codePoint % 0x10000 >= 0xfffe;

const LEADING_BLANKS = /^[ \t\r\n]*/;

// QSDM protocol tags, and qsdm20- (a reserved QSDM prefix); ASCII letters in
// any case.
const RESERVED_PREFIX = /^(qsdm20-|qsdm[/.:])/i;

/** The first rule the message breaks, or null when Hive may sign it. */
export const qsdmTextMessageProblem = (
  message: string
): QsdmTextRefusal | null => {
  const head = message.replace(LEADING_BLANKS, '');
  if (head === '') return 'empty';
  const bytes = Buffer.from(message, 'utf8');
  // A lone surrogate would be signed as U+FFFD, not as what was shown.
  if (bytes.toString('utf8') !== message) return 'not-utf8';
  if (bytes.length === 32) return 'digest-length';
  const codePoints = Array.from(message, (ch) => ch.codePointAt(0) as number);
  for (let index = 0; index < codePoints.length; index += 1) {
    const codePoint = codePoints[index];
    if (codePoint === 0xfffd) return 'replacement-character';
    if (codePoint === 0x0d) {
      if (codePoints[index + 1] !== 0x0a) return 'control-character';
    } else if (
      (codePoint < 0x20 && codePoint !== 0x09 && codePoint !== 0x0a) ||
      (codePoint >= 0x7f && codePoint <= 0x9f)
    ) {
      return 'control-character';
    } else if (isInvisible(codePoint)) {
      return 'invisible-character';
    }
  }
  if (head.startsWith('{') || head.startsWith('[')) return 'json';
  if (RESERVED_PREFIX.test(head)) return 'reserved-prefix';
  return null;
};

/**
 * The exact bytes Hive signs for a message, or QsdmTextMessageRefusedError
 * when the message is not plain text under rules qsdm-text-v1.
 */
export const checkQsdmTextMessage = (message: string): Buffer => {
  const problem = qsdmTextMessageProblem(message);
  if (problem) throw new QsdmTextMessageRefusedError(problem);
  return Buffer.from(message, 'utf8');
};
