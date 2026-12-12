import fs from 'fs';
import path from 'path';

import { expect, test } from '@playwright/test';

import {
  evaluateMain,
  goTo,
  Hive,
  launchHive,
  setUpProfile,
  unlock,
} from './support/hive';
import { MockApi, startMockApi } from './support/mockApi';

import type { Page } from '@playwright/test';

// Settings > Wallet fits on one page: in a maximized 1916x1057 window it needs
// no scrolling at all and every control is in view; in a 1366x768 window the
// settings page scrolls and every control can still be reached; Create, Restore
// and Import open in their own window, fully in view. Screenshots go to the
// test's output folder (or to QSDM_HIVE_E2E_SHOTS when it is set).
test.describe.configure({ mode: 'serial' });

// The checks measure real window sizes (up to 1916x1057) against Hive's own
// zoom. They run on Windows only: a virtual Linux display (xvfb in CI) may have
// a smaller screen than the window sizes the checks need.
test.skip(
  process.platform !== 'win32',
  'Windows only: the layout checks need a 1916x1057 window, which a virtual Linux display may not allow'
);

// A throwaway passphrase for a throwaway test wallet; not a secret.
const WALLET_PASSPHRASE = 'test-only-e2e-layout-passphrase';

const LARGE = { width: 1916, height: 1057 };
const SMALL = { width: 1366, height: 768 };

const DIALOGS = [
  { button: 'Create New Wallet', shot: 'wallet-dialog-create' },
  { button: 'Restore with 24 Words', shot: 'wallet-dialog-restore' },
  { button: 'Import Existing Wallet', shot: 'wallet-dialog-import' },
];

let api: MockApi;
let hive: Hive;
let page: Page;
const pageErrors: string[] = [];

const shot = async (name: string, outputDir: string) => {
  const dir = process.env.QSDM_HIVE_E2E_SHOTS || outputDir;
  fs.mkdirSync(dir, { recursive: true });
  await page.screenshot({ path: path.join(dir, `${name}.png`) });
};

// The window's content area in window pixels. Hive draws at its own zoom
// (setZoomLevel -0.3, about 0.95), so the page sees a slightly larger CSS size.
const setSize = async (size: { width: number; height: number }) => {
  await page.setViewportSize(size);
  const zoom = await evaluateMain<number>(hive.app, ({ BrowserWindow }) =>
    BrowserWindow.getAllWindows()[0].webContents.getZoomFactor()
  );
  // The page's size times the zoom is the window size (to a pixel or two).
  await expect
    .poll(() =>
      page.evaluate(
        ({ z, w, h }) =>
          Math.abs(window.innerWidth * z - w) <= 2 &&
          Math.abs(window.innerHeight * z - h) <= 2,
        { z: zoom, w: size.width, h: size.height }
      )
    )
    .toBe(true);
  await page.waitForTimeout(500);
};

type ControlProblem = { control: string; why: string };

// Every control on the settings page (or in the open dialog): rendered, inside
// the window, not cut off by any scrolling box around it, and the one the
// mouse would hit at its centre. With reach=true each control is first
// scrolled into view, the way a person scrolls to it.
const checkControls = (p: Page, scope: 'page' | 'dialog', reach: boolean) =>
  p.evaluate(
    ({ inScope, scrollFirst }) => {
      const root =
        inScope === 'dialog'
          ? (document.querySelector('[role="dialog"]') as HTMLElement)
          : (document.querySelector(
              '[data-testid="main-content"]'
            ) as HTMLElement);
      if (!root) return { count: 0, problems: [{ control: '-', why: 'none' }] };
      const controls = Array.from(
        root.querySelectorAll<HTMLElement>(
          'button, input, select, textarea, [role="tab"], [role="button"]'
        )
      ).filter((el) => el.getClientRects().length > 0);
      const problems: { control: string; why: string }[] = [];
      const name = (el: HTMLElement) =>
        `${el.tagName.toLowerCase()} "${(
          el.getAttribute('aria-label') ||
          el.textContent ||
          el.id ||
          el.getAttribute('placeholder') ||
          ''
        )
          .trim()
          .slice(0, 40)}"`;
      controls.forEach((el) => {
        // Into the middle of the window, as a person scrolls to it (the e2e
        // mock leaves Hive's canonical-chain warning at the window's bottom).
        if (scrollFirst) el.scrollIntoView({ block: 'center' });
        const r = el.getBoundingClientRect();
        if (
          r.top < 0 ||
          r.left < 0 ||
          r.bottom > window.innerHeight + 0.5 ||
          r.right > window.innerWidth + 0.5
        ) {
          problems.push({ control: name(el), why: 'outside the window' });
          return;
        }
        for (
          let box = el.parentElement;
          box && box !== document.body;
          box = box.parentElement
        ) {
          const style = getComputedStyle(box);
          if (/(auto|scroll|hidden)/.test(style.overflowY + style.overflowX)) {
            const b = box.getBoundingClientRect();
            if (
              r.top < b.top - 0.5 ||
              r.bottom > b.bottom + 0.5 ||
              r.left < b.left - 0.5 ||
              r.right > b.right + 0.5
            ) {
              problems.push({ control: name(el), why: 'cut off by its box' });
              return;
            }
          }
        }
        const hit = document.elementFromPoint(
          r.left + r.width / 2,
          r.top + r.height / 2
        );
        if (!hit || !(hit === el || el.contains(hit) || hit.contains(el))) {
          problems.push({ control: name(el), why: 'covered' });
        }
      });
      return { count: controls.length, problems };
    },
    { inScope: scope, scrollFirst: reach }
  ) as Promise<{ count: number; problems: ControlProblem[] }>;

const mainScroll = (p: Page) =>
  p.evaluate(() => {
    const main = document.querySelector(
      '[data-testid="main-content"]'
    ) as HTMLElement;
    const doc = document.scrollingElement as HTMLElement;
    return {
      scrollHeight: main.scrollHeight,
      clientHeight: main.clientHeight,
      docScrollHeight: doc.scrollHeight,
      docClientHeight: doc.clientHeight,
    };
  });

const checkDialog = async (button: string) => {
  await page.getByRole('button', { name: button, exact: true }).click();
  const dialog = page.getByRole('dialog', { name: button });
  await expect(dialog).toBeVisible();
  const fit = await dialog.evaluate((el) => {
    const r = el.getBoundingClientRect();
    const body = el.lastElementChild as HTMLElement;
    return {
      inWindow:
        r.top >= 0 &&
        r.left >= 0 &&
        r.bottom <= window.innerHeight &&
        r.right <= window.innerWidth,
      scrolls: body.scrollHeight > body.clientHeight,
    };
  });
  expect(fit).toEqual({ inWindow: true, scrolls: false });
  const controls = await checkControls(page, 'dialog', false);
  expect(controls.problems).toEqual([]);
  expect(controls.count).toBeGreaterThan(2);
};

const closeDialog = async (button: string) => {
  await page
    .getByRole('dialog', { name: button })
    .getByRole('button', { name: 'Close', exact: true })
    .click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
};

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

test('a wallet with recent transactions in Settings > Wallet', async () => {
  await expect(page.getByText('three simple steps.')).toBeVisible();
  await setUpProfile(page);
  await unlock(page);
  await setSize(LARGE);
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
  // While the words are shown, the window can only be left with this button.
  await expect(
    page.getByRole('dialog').getByRole('button', { name: 'Close' })
  ).toHaveCount(0);
  await page
    .getByRole('button', { name: 'I Saved These Words', exact: true })
    .click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.getByText('Active', { exact: true }).first()).toBeVisible();
  await expect(page.getByText('Signer ready', { exact: true })).toBeVisible();
  await expect(page.getByText('+12.5 CELL')).toBeVisible();
});

test('1916x1057: one page, no scrolling, every control in view', async () => {
  await setSize(LARGE);
  const scroll = await mainScroll(page);
  expect(scroll.scrollHeight).toBeLessThanOrEqual(scroll.clientHeight);
  expect(scroll.docScrollHeight).toBeLessThanOrEqual(scroll.docClientHeight);
  const controls = await checkControls(page, 'page', false);
  expect(controls.problems).toEqual([]);
  expect(controls.count).toBeGreaterThan(15);
  for (const name of [
    'QSDM Account',
    'Refresh',
    'Backup JSON',
    'Export Words',
    'Create New Wallet',
    'Restore with 24 Words',
    'Import Existing Wallet',
    'Rename',
    'Send CELL',
    'Show Profiles',
  ]) {
    // eslint-disable-next-line no-await-in-loop
    await expect(
      page.getByRole('button', { name, exact: true }).first()
    ).toBeInViewport({ ratio: 1 });
  }
  for (const text of [
    'Address',
    'Balance',
    'Nonce',
    'Recovery and backup',
    'Keystore JSON:',
    'Local Passphrase:',
    'Recent transactions',
    'Wallets',
    'Connected Sites',
  ]) {
    // eslint-disable-next-line no-await-in-loop
    await expect(page.getByText(text, { exact: true }).first()).toBeInViewport({
      ratio: 1,
    });
  }
  await shot('wallet-layout-1916x1057', test.info().outputDir);
});

test('the passphrase field shows only when Export Words needs it', async () => {
  const field = page.getByLabel('Wallet passphrase for recovery export');
  await expect(field).toHaveCount(0);
  await page.getByRole('button', { name: 'Export Words', exact: true }).click();
  await expect(field).toBeVisible();
  await expect(field).toBeFocused();
  await expect(
    page.getByRole('button', { name: 'Export Words', exact: true })
  ).toBeDisabled();
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(field).toHaveCount(0);
});

test('for the record: the window heights that need no scrolling', async () => {
  // No pass or fail here: the run's log shows where scrolling starts, at full
  // width and at the width of a 1920-pixel screen scaled to 125 %.
  const rows: string[] = [];
  for (const width of [1916, 1533]) {
    for (const height of [1000, 940, 880, 840, 800]) {
      // eslint-disable-next-line no-await-in-loop
      await setSize({ width, height });
      // eslint-disable-next-line no-await-in-loop
      const scroll = await mainScroll(page);
      rows.push(
        `${width}x${height}: ${
          scroll.scrollHeight <= scroll.clientHeight
            ? 'no scrolling'
            : `scrolls ${scroll.scrollHeight - scroll.clientHeight}px`
        }`
      );
    }
  }
  // eslint-disable-next-line no-console
  console.log(`WALLET-LAYOUT ${rows.join('; ')}`);
  test
    .info()
    .annotations.push({ type: 'heights', description: rows.join('; ') });
  await setSize(LARGE);
});

test('1916x1057: Create, Restore and Import open fully in view', async () => {
  await setSize(LARGE);
  for (const { button, shot: name } of DIALOGS) {
    // eslint-disable-next-line no-await-in-loop
    await checkDialog(button);
    if (button === 'Create New Wallet') {
      const switchNow = page.getByRole('checkbox', {
        name: 'Switch to the new wallet now',
      });
      // eslint-disable-next-line no-await-in-loop
      await expect(switchNow).toBeVisible();
      // eslint-disable-next-line no-await-in-loop
      await expect(switchNow).not.toBeChecked();
    }
    // eslint-disable-next-line no-await-in-loop
    await shot(name, test.info().outputDir);
    // eslint-disable-next-line no-await-in-loop
    await closeDialog(button);
  }
  // Escape closes a dialog too.
  await page
    .getByRole('button', { name: 'Import Existing Wallet', exact: true })
    .click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('1366x768: the page scrolls and every control can be reached', async () => {
  await setSize(SMALL);
  const scroll = await mainScroll(page);
  expect(scroll.scrollHeight).toBeGreaterThan(scroll.clientHeight);
  expect(scroll.docScrollHeight).toBeLessThanOrEqual(scroll.docClientHeight);
  await page.evaluate(() => {
    (
      document.querySelector('[data-testid="main-content"]') as HTMLElement
    ).scrollTop = 0;
  });
  await shot('wallet-layout-1366x768-top', test.info().outputDir);
  const controls = await checkControls(page, 'page', true);
  expect(controls.problems).toEqual([]);
  expect(controls.count).toBeGreaterThan(15);
  await page.evaluate(() => {
    const main = document.querySelector(
      '[data-testid="main-content"]'
    ) as HTMLElement;
    main.scrollTop = main.scrollHeight;
  });
  await page.waitForTimeout(300);
  await shot('wallet-layout-1366x768-bottom', test.info().outputDir);
});

test('1366x768: the dialogs are fully in view too', async () => {
  await setSize(SMALL);
  for (const { button } of DIALOGS) {
    // eslint-disable-next-line no-await-in-loop
    await page
      .getByRole('button', { name: button, exact: true })
      .scrollIntoViewIfNeeded();
    // eslint-disable-next-line no-await-in-loop
    await checkDialog(button);
    // eslint-disable-next-line no-await-in-loop
    await closeDialog(button);
  }
});

test('no page errors on the wallet page', async () => {
  expect(pageErrors).toEqual([]);
});
