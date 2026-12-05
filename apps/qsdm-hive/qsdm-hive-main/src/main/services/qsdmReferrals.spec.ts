/**
 * @jest-environment node
 */

import axios from 'axios';

import { registerQsdmReferral } from './qsdmReferrals';

const mockSignQsdmReferralEnvelopeWithCli = jest.fn();

jest.mock('axios', () => ({
  get: jest.fn(),
  post: jest.fn(),
  isAxiosError: (error: any) => Boolean(error?.isAxiosError),
}));

jest.mock('./qsdmCanonicalChain', () => ({
  assertQsdmCanonicalChainSafety: jest.fn().mockResolvedValue({ safe: true }),
}));

jest.mock('./qsdmTaskActionSigner', () => ({
  getQsdmTaskActionSender: () => 'a'.repeat(64),
}));

jest.mock('./qsdmTaskActions', () => ({
  signQsdmReferralEnvelopeWithCli: (canonicalEnvelope: string) =>
    mockSignQsdmReferralEnvelopeWithCli(canonicalEnvelope),
}));

const mockedAxiosPost = axios.post as jest.Mock;

describe('registerQsdmReferral', () => {
  beforeEach(() => {
    mockSignQsdmReferralEnvelopeWithCli.mockReset();
    mockSignQsdmReferralEnvelopeWithCli.mockResolvedValue({
      address: 'a'.repeat(64),
      public_key: 'public-key',
      signature: 'signature',
    });
    mockedAxiosPost.mockReset();
    mockedAxiosPost.mockResolvedValue({ data: { status: 'registered' } });
  });

  it('signs the registration with the referral signer', async () => {
    await expect(
      registerQsdmReferral({ referrer: 'b'.repeat(64), referralCode: 'ABCDEF' })
    ).resolves.toEqual({ status: 'registered' });

    expect(mockSignQsdmReferralEnvelopeWithCli).toHaveBeenCalledTimes(1);
    const [canonicalEnvelope] = mockSignQsdmReferralEnvelopeWithCli.mock
      .calls[0] as [string];
    const envelope = JSON.parse(canonicalEnvelope) as Record<string, unknown>;
    expect(envelope).toMatchObject({
      referrer: 'b'.repeat(64),
      referred: 'a'.repeat(64),
      referral_code: 'ABCDEF',
      signature: '',
    });
    expect(envelope.id).toMatch(/^hive_ref_\d+_[0-9a-f]{16}$/);
    expect(mockedAxiosPost).toHaveBeenCalledWith(
      expect.stringMatching(/\/referrals\/register-signed$/),
      expect.objectContaining({
        id: envelope.id,
        signature: 'signature',
        public_key: 'public-key',
      }),
      { timeout: 10000 }
    );
  });
});
