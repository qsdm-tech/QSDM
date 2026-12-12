/**
 * @jest-environment node
 */

import axios from 'axios';

import { linkSkyFangWalletByCode } from './skyFangWalletLink';

const mockSignQsdmTextMessage = jest.fn();

jest.mock('axios', () => ({
  get: jest.fn(),
  post: jest.fn(),
  isAxiosError: (error: any) => Boolean(error?.isAxiosError),
}));

jest.mock('./qsdmTaskActions', () => ({
  signQsdmTextMessage: (message: string) => mockSignQsdmTextMessage(message),
}));

const mockedAxiosGet = axios.get as jest.Mock;
const mockedAxiosPost = axios.post as jest.Mock;

describe('linkSkyFangWalletByCode', () => {
  const originalSkyFangBaseUrl = process.env.QSDM_SKYFANG_BASE_URL;

  beforeEach(() => {
    delete process.env.QSDM_SKYFANG_BASE_URL;
    mockSignQsdmTextMessage.mockReset();
    mockedAxiosGet.mockReset();
    mockedAxiosPost.mockReset();
  });

  afterAll(() => {
    if (originalSkyFangBaseUrl === undefined) {
      delete process.env.QSDM_SKYFANG_BASE_URL;
    } else {
      process.env.QSDM_SKYFANG_BASE_URL = originalSkyFangBaseUrl;
    }
  });

  it('signs the Sky Fang challenge as a text message', async () => {
    const address = 'a'.repeat(64);
    const message = 'QSDM-LINK:ABCD1234:0123456789abcdef0123456789abcdef';
    mockedAxiosGet.mockResolvedValue({
      data: { code: 'ABCD1234', message, account: 'player-1' },
    });
    mockSignQsdmTextMessage.mockResolvedValue({
      address,
      public_key: 'public-key',
      signature: 'signature',
    });
    mockedAxiosPost.mockResolvedValue({
      data: { ok: true, address, linked_at: '2026-12-18T19:00:00Z' },
    });

    await expect(
      linkSkyFangWalletByCode({ code: 'ABCD1234' })
    ).resolves.toMatchObject({
      ok: true,
      code: 'ABCD1234',
      address,
      publicKey: 'public-key',
      account: 'player-1',
      site: 'https://skyfang.xyz',
    });
    expect(mockedAxiosGet).toHaveBeenCalledWith(
      'https://skyfang.xyz/api/qsdm/link-challenge?code=ABCD1234',
      { timeout: 15000 }
    );
    expect(mockSignQsdmTextMessage).toHaveBeenCalledWith(message);
    expect(mockedAxiosPost).toHaveBeenCalledWith(
      'https://skyfang.xyz/api/qsdm/link',
      { code: 'ABCD1234', public_key: 'public-key', signature: 'signature' },
      { timeout: 15000 }
    );
  });
});
