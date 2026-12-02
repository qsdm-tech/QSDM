import fs from 'fs';
import path from 'path';

import { expect, test } from '@playwright/test';
import { hash } from 'bcryptjs';

import { E2E_PIN, evaluateMain, goTo, Hive, launchHive } from './support/hive';
import { MockApi, startMockApi } from './support/mockApi';

import type { Page } from '@playwright/test';

// A click-through of the screens React Router drives, in one fresh profile:
// app start, the onboarding screens (Access PIN, a new Hive profile), unlock,
// a new CELL wallet, every settings tab, the task list with the Bug Bounty
// row, and a qsdm-hive:// deep link. Each step leaves a screenshot in the
// test's output folder (or in QSDM_HIVE_E2E_SHOTS when it is set).
test.describe.configure({ mode: 'serial' });

// A throwaway passphrase for a throwaway test wallet; not a secret.
const WALLET_PASSPHRASE_1 = 'e2e-click-test-passphrase';

const SETTINGS_TABS: { label: string; route: string }[] = [
  { label: 'General', route: '/settings/general' },
  { label: 'Wallet', route: '/settings/wallet' },
  { label: 'Task Extensions', route: '/settings/extensions' },
  { label: 'Automate Node', route: '/settings/automate-node' },
  { label: 'Networking', route: '/settings/network' },
  { label: 'Help', route: '/settings/help' },
];

type HiveRendererApi = {
  getUserConfig: () => Promise<Record<string, unknown> | null>;
  storeUserConfig: (payload: {
    settings: Record<string, unknown>;
  }) => Promise<boolean>;
};

let api: MockApi;
let hive: Hive;
let page: Page;
let shotIndex = 0;
const pageErrors: string[] = [];

const shot = async (name: string, outputDir: string) => {
  shotIndex += 1;
  const dir = process.env.QSDM_HIVE_E2E_SHOTS || outputDir;
  fs.mkdirSync(dir, { recursive: true });
  const file = path.join(
    dir,
    `${String(shotIndex).padStart(2, '0')}-${name}.png`
  );
  await page.screenshot({ path: file });
  return file;
};

const hashRoute = (p: Page) => new URL(p.url()).hash.replace(/^#/, '');

test.beforeAll(async () => {
  api = await startMockApi();
  hive = await launchHive(api);
  page = hive.page;
  // cspell:ignore pageerror
  page.on('pageerror', (error) => pageErrors.push(error.message));
});

test.afterAll(async () => {
  await hive?.close();
  await api?.close();
});

test('app start: the first-run screen', async () => {
  await expect(page.getByText('three simple steps.')).toBeVisible();
  await shot('app-start', test.info().outputDir);
});

test('onboarding: an Access PIN and a new Hive profile, through the screens', async () => {
  await page.getByRole('button', { name: 'Start now!', exact: true }).click();
  await expect(page.getByText('Confirm your Access PIN.')).toBeVisible();
  await page.waitForURL(/#\/onboarding\/create-pin/);
  await shot('onboarding-create-pin', test.info().outputDir);

  const digits = page.locator('input:not([type="checkbox"])');
  await expect(digits).toHaveCount(12);
  await digits.nth(0).click();
  await page.keyboard.type(E2E_PIN, { delay: 50 });
  await digits.nth(6).click();
  await page.keyboard.type(E2E_PIN, { delay: 50 });
  await page.locator('#link-checkbox').check();
  await page.getByRole('button', { name: 'Log in', exact: true }).click();

  await page.waitForURL(
    /#\/onboarding\/create-or-import-key\/pick-key-creation-method/
  );
  await expect(
    page.getByText('Create a local Hive profile for this device.')
  ).toBeVisible();
  await page.locator('input[type="text"]').fill('Desktop');
  await shot('onboarding-new-profile', test.info().outputDir);
  await page
    .getByRole('button', { name: 'Create Hive Profile', exact: true })
    .click();

  await page.waitForURL(/#\/onboarding\/create-or-import-key\/backup-key-now/, {
    timeout: 90_000,
  });
  await expect(
    page.getByRole('button', { name: 'Back Up QSDM Wallet', exact: true })
  ).toBeVisible();
  await shot('onboarding-backup', test.info().outputDir);

  // The remaining onboarding steps fund a wallet and start a first task on
  // the network; the profile is marked done instead, keeping the Access PIN
  // the screens just saved (as a hash).
  const pinHash = await hash(E2E_PIN, 10);
  await page.evaluate(async (hashedPin) => {
    const { main } = window as unknown as { main: HiveRendererApi };
    const settings = (await main.getUserConfig()) || {};
    await main.storeUserConfig({
      settings: {
        ...settings,
        pin: settings.pin || hashedPin,
        onboardingCompleted: true,
        launchOnRestart: false,
      },
    });
  }, pinHash);
});

test('unlock: the Access PIN opens Hive', async () => {
  await page.evaluate(() => {
    window.location.hash = '#/';
    window.location.reload();
  });
  await page.waitForURL(/#\/unlock/, { timeout: 120_000 });
  const firstDigit = page.locator('input').first();
  await expect(firstDigit).toBeVisible();
  await shot('unlock', test.info().outputDir);
  await firstDigit.click();
  await page.keyboard.type(E2E_PIN, { delay: 50 });
  await page.waitForURL((url) => !url.hash.startsWith('#/unlock'), {
    timeout: 60_000,
  });
  await page.waitForTimeout(1500);
  await shot('after-unlock', test.info().outputDir);
});

test('new wallet: Settings > Wallet creates a CELL wallet', async () => {
  await goTo(page, '/settings/wallet');
  await page
    .getByRole('button', { name: 'Create New Wallet', exact: true })
    .click();
  await page.locator('#qsdm-new-passphrase').fill(WALLET_PASSPHRASE_1);
  await page.locator('#qsdm-confirm-passphrase').fill(WALLET_PASSPHRASE_1);
  await page
    .getByRole('button', { name: 'Create Wallet', exact: true })
    .click();
  await expect(
    page.getByText('Write down these 24 QSDM Recovery Words')
  ).toBeVisible({ timeout: 90_000 });
  await expect(page.locator('ol li')).toHaveCount(24);
  await page
    .getByRole('button', { name: 'I Saved These Words', exact: true })
    .click();
  await expect(page.getByText('Active', { exact: true }).first()).toBeVisible();
  await shot('settings-wallet-new-wallet', test.info().outputDir);
});

test('settings: every tab opens from the side bar', async () => {
  await goTo(page, '/settings/general');
  await page.waitForURL(/#\/settings\/general/);
  const settingsPage = page;
  for (const { label, route } of SETTINGS_TABS) {
    // eslint-disable-next-line no-await-in-loop
    await page
      .getByRole('button', { name: label, exact: true })
      .first()
      .click();
    // eslint-disable-next-line no-await-in-loop
    await expect.poll(() => hashRoute(settingsPage)).toBe(route);
    // eslint-disable-next-line no-await-in-loop
    await page.waitForTimeout(800);
    // eslint-disable-next-line no-await-in-loop
    await shot(`settings-${route.split('/').pop()}`, test.info().outputDir);
  }
  // The Lock tab locks Hive at once: the unlock screen, then the PIN again.
  await page.getByRole('button', { name: 'Lock', exact: true }).first().click();
  await page.waitForURL(/#\/unlock/, { timeout: 30_000 });
  const firstDigit = page.locator('input').first();
  await expect(firstDigit).toBeVisible();
  await shot('settings-lock-then-unlock', test.info().outputDir);
  await firstDigit.click();
  await page.keyboard.type(E2E_PIN, { delay: 50 });
  await page.waitForURL((url) => !url.hash.startsWith('#/unlock'), {
    timeout: 60_000,
  });
});

test('tasks: the task list with the Bug Bounty row', async () => {
  await goTo(page, '/add-tasks');
  const row = page.locator('#bug-bounty-row');
  await expect(row).toBeVisible({ timeout: 60_000 });
  await expect(row.getByText('QSDM Bug Bounty')).toBeVisible();
  await row.getByRole('button', { name: 'Details', exact: true }).click();
  await expect(row.getByText('Your bounty total')).toBeVisible();
  await shot('tasks-bug-bounty', test.info().outputDir);
});

test('deep link: qsdm-hive://open?route=/settings/help opens that tab', async () => {
  await goTo(page, '/my-node');
  await page.waitForURL(/#\/my-node/);
  await page.waitForTimeout(1000);
  await evaluateMain(hive.app, ({ app }) => {
    app.emit('second-instance', {}, [
      'qsdm-hive',
      'qsdm-hive://open?route=/settings/help',
    ]);
  });
  await expect
    .poll(() => hashRoute(page), { timeout: 30_000 })
    .toBe('/settings/help');
  await page.waitForTimeout(800);
  await shot('deep-link-settings-help', test.info().outputDir);
  // A route outside the deep-link list is ignored.
  await evaluateMain(hive.app, ({ app }) => {
    app.emit('second-instance', {}, [
      'qsdm-hive',
      'qsdm-hive://open?route=/unlock',
    ]);
  });
  await page.waitForTimeout(1500);
  expect(hashRoute(page)).toBe('/settings/help');
});

test('no page errors during the click-through', async () => {
  expect(pageErrors).toEqual([]);
});
