# QSDM Wallet Extension

The extension lets websites use the active wallet in QSDM Hive. It is a secure
provider, not a second wallet vault: it never stores a private key, keystore
JSON, or passphrase.

## User flow

1. A supported website opens `https://qsdm.tech/wallet-start.html?login=new`.
2. When the provider is installed, the website asks the extension to open
   `home.html#/onboarding/welcome?login=new`. It never hard-codes or navigates
   to a browser-specific extension ID.
3. If the provider is missing, the handoff opens the official QSDM extension
   download instead.
4. Select **Use QSDM Hive Wallet** and approve the requesting website in Hive.

The website remains connected to that public address until the user disconnects
it in the extension or revokes it under **Hive > Settings > Wallet > Connected
Sites**. Signatures and CELL transfers always require a fresh Hive approval.

There is no separate extension account, password, recovery phrase, or wallet
import. This avoids creating another copy of the user's wallet secrets.

**Sign in to QSDM Account** on the onboarding page opens
`https://qsdm.tech/account/?login=wallet&source=extension`. The account page
shows the sign-in methods QSDM Account has turned on. Today that is wallet
sign-in: Hive shows the sign-in message and signs it after you approve.
Email (a short-lived one-time link) and Telegram (Authorization Code + PKCE,
ID token checked by the server) are built but turned off on qsdm.tech. The
extension collects no email or Telegram identity and holds no Telegram, SMTP,
or account-service credentials. Google and Apple login are not included.

QSDM Account keeps a verified identity and linked public wallet addresses.
It does not synchronize site approvals, private keys, keystores, passphrases,
or recovery phrases. Those remain local to Hive.

A message that names a website on an `Origin:` line (the QSDM Account sign-in
and wallet-link messages do) is signed only for that website. When another
site asks for it, the extension refuses it before any window (error code
`4100`), and Hive refuses it too. A QSDM Account message without a website is
refused the same way.

## Wallet dashboard

Extension 0.6.0 is a full wallet in the toolbar popup (`popup.html`), without
moving custody into the browser. The same wallet opens in a tab with the expand
button (`popup.html?full=1`; the old `home.html#/wallet` link lands there):

- **Wallet**: the active Hive wallet's address (copy), the live CELL balance
  with hide and refresh, CELL sent from this browser that is not in a block yet
  (**Pending out**), **Receive**, **Send** and **History**, and the three latest
  transfers;
- **Receive**: the address as a QR code drawn locally (`qr.js`, MIT) and in
  groups of eight characters, with a link to it in the QSDM Explorer;
- **Send**: recipient and amount (with **MAX**), checked against the balance,
  then a review of from, to, amount, the network fee (0 CELL) and the total
  before QSDM Hive is asked; the result shows the transaction id and its
  Explorer page;
- **History**: the transfers sent from this browser, and the transfers to and
  from this wallet in the most recent 1,000 blocks with their confirmations
  once QSDM's public API answers the extension (read-only, through the
  background worker); every row opens in the QSDM Explorer;
- **Sites**: connect or disconnect the current website, and the number of
  connected sites Hive keeps;
- **Settings**: light, dark or automatic theme; hide balances by default;
  links to the wallets in Hive, QSDM Account and the Explorer.

Websites that ask to connect, to sign a message, or to send CELL first open the
extension's approval window (`approve.html`) with the requesting origin and the
exact request. **Cancel** refuses it (provider error code 4001); continuing
hands it to QSDM Hive, which shows it again and decides.

Every transfer displays the exact recipient and amount in QSDM Hive before it
is signed. Closing Hive makes balance and transfer actions unavailable. The
extension cannot export a key, recovery phrase, keystore, or passphrase, and
its internal pages are not allowed to request arbitrary message signatures.
QSDM currently supports CELL on these wallet surfaces; other currencies or
tokens are not implied by the interface. The fonts are Outfit and IBM Plex
Mono (SIL Open Font License, `OFL-*.txt`).

## Installation

Packaged Hive releases register the native browser bridge automatically for
the current user. This requires no administrator access. The extension has the
stable Chromium ID `habkkkednignfkoffhpbjahcjbikkahh` and Firefox ID
`qsdm-wallet@qsdm.tech`.

The consumer release path is one named browser-store listing per browser:

- Google Chrome: Chrome Web Store
- Microsoft Edge: Microsoft Edge Add-ons
- Brave: the approved Chrome Web Store listing
- Mozilla Firefox: Firefox Add-ons

None of these listings is published yet; extension 0.6.0 has been in Chrome
Web Store review since 2026-11-06. Until approval, Chrome, Edge, Chromium,
and Brave developers can download the advanced Chromium ZIP and install it
once:

1. Open the browser extensions page and enable developer mode.
2. Extract the ZIP, choose **Load unpacked**, and select the extracted folder.
3. Start or restart QSDM Hive.

Chrome, Edge, Chromium, and Brave are supported through that manual flow.
Firefox 128 or newer is supported by the Firefox package, but normal Firefox
releases require Mozilla signing for a persistent installation. The unsigned
Firefox ZIP is a store-submission and temporary-testing artifact, not a normal
consumer installer. Users upgrading from the old random-ID Chromium build
should remove it and load the current package once.

`package-extension.ps1` produces a universal development ZIP, a legacy
Chromium ZIP, explicit Chrome, Edge, and Brave store-submission ZIPs, and a
Firefox store-submission ZIP. The three Chromium-family submission files have
the same verified payload but distinct names so an operator cannot confuse the
target store. The browser-specific packages omit manifest keys that belong only
to the other browser family. See [STORE_SUBMISSION.md](STORE_SUBMISSION.md).

The Chrome Web Store assigned production ID
`homapiejinlbjdhhdegcbnldkpkodepo` during the first upload. Hive authorizes
that ID, the pinned development ID, and interim CRX ID
`nmmhneekhgaegpmbnhiacglhoncicflc` explicitly. Never add a wildcard or an
operator-supplied origin to the native-host manifest.

A self-hosted CRX is not the general Windows installer: consumer Chrome on
Windows and macOS accepts direct extension installation only through the Chrome
Web Store. Edge and managed Chromium deployments can use CRX packages, while
normal Firefox releases require a Mozilla-signed XPI. QSDM therefore keeps ZIP
archives under Advanced manual installation and activates each named store
button only after that store has approved the release.

The separately signed interim CRX is for Linux Chromium and managed-browser
deployment only. Build it with `package-crx.ps1` and a protected private key;
never commit or publish the PEM file. Its Linux self-update feed is
`https://qsdm.tech/downloads/qsdm-hive-wallet-extension-updates.xml`.

The scripts in `native-host` remain available for development diagnostics;
normal packaged installs do not require running them manually.

## Website API

```js
const [address] = await window.qsdm.request({
  method: "qsdm_requestAccounts",
});

const signature = await window.qsdm.request({
  method: "qsdm_signMessage",
  params: { message: "QSDM ownership challenge" },
});

const transfer = await window.qsdm.request({
  method: "qsdm_sendTransaction",
  params: {
    recipient: "QSDM_RECIPIENT_ADDRESS",
    amount: 1.25,
  },
});
```

Supported website methods are `qsdm_requestAccounts`, `qsdm_accounts`,
`qsdm_getBalance`, `qsdm_signMessage`, `qsdm_sendTransaction`,
`qsdm_sendTokenTransaction`, `qsdm_tokenTransactionStatus`, and
`qsdm_disconnect`. `qsdm_openOnboarding` is an extension-local navigation
request: it opens the internal onboarding page and never reaches Hive or QSDM
Core.

`qsdm_requestAccounts` (for a site not connected yet), `qsdm_signMessage` and
`qsdm_sendTransaction` open the approval window first, so they can take as long
as a person needs (the provider waits up to 15 minutes for them). When the
person cancels, the promise rejects with an `Error` whose `code` is `4001`:

```js
try {
  await window.qsdm.request({ method: "qsdm_requestAccounts" });
} catch (error) {
  if (error.code === 4001) showMessage("Connection cancelled.");
}
```

QSDM Hive 1.4.30 and later sign plain text only with `qsdm_signMessage`. Hive
checks the message before its own approval window opens. When it refuses one,
Hive shows no approval and signs nothing, and the request rejects with an
`Error` whose message is Hive's refusal text. That text begins
`QSDM Hive signs plain text only.`, says which messages Hive does not sign, and
ends `Nothing was signed.`

### QSDM-20 tokens

With extension 0.7.0 and QSDM Hive 1.4.32 or later, a connected website can ask
for a token transaction. The payload is a QSDM-20 action exactly as in
[QSDM_20.md](../../QSDM/docs/docs/QSDM_20.md): `create`, `mint`, `transfer`,
`burn` or `renounce`, with amounts as base-unit strings.

```js
let answer = await window.qsdm.request({
  method: "qsdm_sendTokenTransaction",
  params: {
    payload: {
      action: "create",
      symbol: "GOLD",
      name: "Gold",
      decimals: 8,
      max_supply: "100000000000000000",
      initial_supply: "0",
      mint: "issuer",
    },
  },
});
while (answer.state === "waiting" || answer.state === "sending") {
  answer = await window.qsdm.request({
    method: "qsdm_tokenTransactionStatus",
    params: { request_id: answer.request_id, state: answer.state },
  });
}
```

Hive refuses a malformed action at once. Otherwise it answers with a
`request_id` and shows its approval window; a status request waits up to 20
seconds for the next state. The final states are:

- `sent`: the network took it. `tx_id` is the transaction, `token` the token ID.
- `unknown`: no answer came back from the network. Read the receipt of `tx_id`
  before asking again.
- `rejected`: the person pressed Reject. Nothing was signed.
- `failed`: `error` says why.

Hive signs with the active wallet, adds the network fee of 100 dust
(0.000001 CELL, burned) and sends the transaction itself. One request per
website can be open at a time. An older extension or Hive rejects the request
with an `Error` that begins `Unsupported QSDM wallet method`.

## Verification

The background worker's approval flow for website requests and its read-only
API relay run in Node, without a browser, Hive or network:

```powershell
node tests/background-approvals.mjs
```

After building the Windows native tools, run:

```powershell
node tests/run-acceptance.mjs
```

The isolated test validates the pinned extension ID, provider, native host,
popup, permissions, signing request, transfer request, and disconnect flow. It
does not open a private wallet or broadcast CELL.

With Hive running, this read-only probe checks the live local bridge:

```powershell
node tests/probe-live-broker.mjs
```
