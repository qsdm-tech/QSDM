/**
 * @jest-environment node
 */

import { dialog, shell } from 'electron';

import axios from 'axios';

import { handleDeepLinks } from './handleDeepLinks';
import { QSDM_TEXT_MESSAGE_REFUSED } from './services/qsdmTextMessagePolicy';

const mockSignQsdmTextMessage = jest.fn();
const mockGetHiveVersionPolicyStatus = jest.fn();

jest.mock('./controllers', () => ({
  storeTaskVariable: jest.fn(),
}));

jest.mock('axios', () => ({
  get: jest.fn(),
  post: jest.fn(),
  isAxiosError: (error: any) => Boolean(error?.isAxiosError),
}));

jest.mock('main/services/qsdmTaskActions', () => ({
  signQsdmTextMessage: (message: string) => mockSignQsdmTextMessage(message),
}));

jest.mock('main/services/hiveVersionPolicy', () => ({
  getHiveVersionPolicyStatus: () => mockGetHiveVersionPolicyStatus(),
}));

const mockedAxiosGet = axios.get as jest.Mock;
const mockedAxiosPost = axios.post as jest.Mock;
const showMessageBox = dialog.showMessageBox as jest.Mock;
const openExternal = shell.openExternal as jest.Mock;

const address = 'a'.repeat(64);
const linkCode = 'ABCD1234';

const skyFangLink = (origin: string) => {
  const params = new URLSearchParams({
    challenge_url: `${origin}/api/qsdm/link-challenge?code=${linkCode}`,
    submit_url: `${origin}/api/qsdm/link`,
    return_url: `${origin}/dashboard/qsdm`,
    code: linkCode,
  });
  return `qsdm-hive://skyfang-link?${params.toString()}`;
};

const dialogTitles = () =>
  showMessageBox.mock.calls.map(
    (call) => (call.at(-1) as { title: string }).title
  );

describe('handleDeepLinks', () => {
  const originalSkyFangBaseUrl = process.env.QSDM_SKYFANG_BASE_URL;

  beforeEach(() => {
    delete process.env.QSDM_SKYFANG_BASE_URL;
    mockSignQsdmTextMessage.mockReset();
    mockSignQsdmTextMessage.mockResolvedValue({
      address,
      public_key: 'public-key',
      signature: 'signature',
    });
    mockGetHiveVersionPolicyStatus.mockReset();
    mockGetHiveVersionPolicyStatus.mockResolvedValue({
      compatible: true,
      reason: 'current',
      currentVersion: '1.4.30',
      requiredVersion: '1.4.30',
    });
    mockedAxiosGet.mockReset();
    mockedAxiosPost.mockReset();
    showMessageBox.mockReset();
    showMessageBox.mockResolvedValue({ response: 0 });
    openExternal.mockReset();
    openExternal.mockResolvedValue(undefined);
  });

  afterAll(() => {
    if (originalSkyFangBaseUrl === undefined) {
      delete process.env.QSDM_SKYFANG_BASE_URL;
    } else {
      process.env.QSDM_SKYFANG_BASE_URL = originalSkyFangBaseUrl;
    }
  });

  it('ignores the retired sign-message link', async () => {
    const warn = jest
      .spyOn(console, 'warn')
      .mockImplementation(() => undefined);
    try {
      await handleDeepLinks([
        'qsdm-hive://sign-message?data=hello%20world&callback=https%3A%2F%2Fexample.com%2Fcb',
      ]);
      expect(warn).toHaveBeenCalledWith(
        'QSDM Hive ignored a qsdm-hive://sign-message link: this link is retired'
      );
    } finally {
      warn.mockRestore();
    }
    expect(showMessageBox).not.toHaveBeenCalled();
    expect(mockSignQsdmTextMessage).not.toHaveBeenCalled();
    expect(openExternal).not.toHaveBeenCalled();
  });

  it('refuses a Sky Fang link from another site before fetching anything', async () => {
    await handleDeepLinks([skyFangLink('https://other.example')]);

    expect(mockedAxiosGet).not.toHaveBeenCalled();
    expect(mockedAxiosPost).not.toHaveBeenCalled();
    expect(mockSignQsdmTextMessage).not.toHaveBeenCalled();
    expect(openExternal).not.toHaveBeenCalled();
    expect(dialogTitles()).toEqual(['Sky Fang wallet link failed']);
    expect(showMessageBox.mock.calls[0][0].message).toBe(
      'This link is not from Sky Fang (https://skyfang.xyz). Nothing was signed.'
    );
  });

  it('never shows or signs a Sky Fang challenge with invisible characters', async () => {
    mockedAxiosGet.mockResolvedValue({
      data: {
        code: linkCode,
        message: `QSDM-LINK:${linkCode}:\u202e0123456789abcdef0123456789abcdef`,
      },
    });

    await handleDeepLinks([skyFangLink('https://skyfang.xyz')]);

    expect(dialogTitles()).not.toContain('Link Sky Fang account');
    expect(dialogTitles()).toEqual(['Sky Fang wallet link failed']);
    expect(showMessageBox.mock.calls[0][0].message).toBe(
      QSDM_TEXT_MESSAGE_REFUSED
    );
    expect(mockSignQsdmTextMessage).not.toHaveBeenCalled();
    expect(mockedAxiosPost).not.toHaveBeenCalled();
  });

  it('does not sign a Sky Fang link while the signed feed says update', async () => {
    mockGetHiveVersionPolicyStatus.mockResolvedValue({
      compatible: false,
      reason: 'version-mismatch',
      currentVersion: '1.4.30',
      requiredVersion: '1.4.31',
    });
    mockedAxiosGet.mockResolvedValue({
      data: {
        code: linkCode,
        message: `QSDM-LINK:${linkCode}:0123456789abcdef0123456789abcdef`,
      },
    });

    await handleDeepLinks([skyFangLink('https://skyfang.xyz')]);

    expect(dialogTitles()).toEqual(['Sky Fang wallet link failed']);
    expect(showMessageBox.mock.calls[0][0].message).toContain(
      'must be updated'
    );
    expect(mockSignQsdmTextMessage).not.toHaveBeenCalled();
    expect(mockedAxiosPost).not.toHaveBeenCalled();
  });

  it('still links a wallet from the real Sky Fang site', async () => {
    const message = `QSDM-LINK:${linkCode}:0123456789abcdef0123456789abcdef`;
    mockedAxiosGet.mockResolvedValue({ data: { code: linkCode, message } });
    mockedAxiosPost.mockResolvedValue({ data: { address } });

    await handleDeepLinks([skyFangLink('https://skyfang.xyz')]);

    expect(mockedAxiosGet).toHaveBeenCalledWith(
      `https://skyfang.xyz/api/qsdm/link-challenge?code=${linkCode}`,
      { timeout: 15000 }
    );
    expect(mockSignQsdmTextMessage).toHaveBeenCalledWith(message);
    expect(mockedAxiosPost).toHaveBeenCalledWith(
      'https://skyfang.xyz/api/qsdm/link',
      { code: linkCode, public_key: 'public-key', signature: 'signature' },
      { timeout: 15000 }
    );
    expect(dialogTitles()).toEqual([
      'Link Sky Fang account',
      'Sky Fang account linked',
    ]);
    expect(openExternal).toHaveBeenCalledTimes(1);
    expect(openExternal.mock.calls[0][0]).toMatch(
      /^https:\/\/skyfang\.xyz\/dashboard\/qsdm\?qsdm_link=success&address=a{64}$/
    );
  });
});
