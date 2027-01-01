## [1.4.33]

- RTX 50 cards can mine. The miner's GPU program had no code for them, so the miner stopped at the start with "no kernel image is available for execution on the device". It now has code for the GTX 16 and RTX 20, 30, 40 and 50 series, and a form the driver can translate for later cards. The release build compiles this program from source and fails when a supported card is missing. For Windows and Linux.
- Mining asks for no stake. The stake field is gone from both miner tasks, a start never stakes on them, and a stopped miner can be started again from My Node without one.
- A free start without a question: a wallet that cannot pay the 10 CELL deposit (the enrollment bond) now sees one window that says what happens, and presses Start mining. Its first 10 CELL of rewards become the deposit. Only a wallet that can pay the deposit at once is asked which way it prefers.
- The deposit is visible while it fills: "3.2 of 10 CELL" with a bar in the miner's details, and the percentage in My Node.
- When the miner cannot start, Hive says why in plain words, for example that the NVIDIA driver is too old, that the graphics card is not supported, or that an antivirus program blocked the miner. The technical details follow below and in the log.
- Available Tasks leaves out the three Edge Worker tasks while the wallet cannot pay their stake. Searching for them still shows them.
- Browser wallet extension: Hive now carries the whole extension 0.7.0, not only a part of it.
- Edge Relay: a worker can only complete a job that was leased to it. A result sent for another worker's job is refused, and that job stays with its worker.
- Native programs: `qsdmcli`, the miner, the CUDA solver, the Edge agent and Edge control (1.3.8) are built from this release's source; the wallet host and the Edge GPU helper are the same files as in Hive 1.4.32.

## [1.4.32]

- Tokens in one step: a website you connected, such as blackbeard.finance, can ask Hive to create a QSDM-20 token, to send, mint or burn one, or to close its minting. Hive checks every field, reads an existing token from the chain, and shows one approval with every detail. After you approve, Hive signs with the active wallet and sends it; the network fee is 0.000001 CELL (burned). For Windows and Linux.
- Browser wallet extension 0.7.0: websites reach this with `qsdm_sendTokenTransaction` and `qsdm_tokenTransactionStatus`. An older extension keeps working for everything else.
- Token transactions and CELL sends from one wallet take turns in Hive, because they share one nonce.
- Native programs: `qsdmcli`, the miner, the Edge agent and Edge control (1.3.8) are built from this release's source; the wallet host, the CUDA solver and the Edge GPU helper are the same files as in Hive 1.4.31.

## [1.4.31]

- Edge programs 1.3.8, built from this release's source. Hive 1.4.30 still carried 1.3.7 from September.
  - A Relay needs two different credentials, one for its workers and one for Mother Hive, and does not start with the same one for both. If you start a Relay yourself with a single `--token-file`, create a second credential with `qsdm-edge-agent token --out mother-hive.token` and use `--agent-token-file` and `--mother-token-file`.
  - Verified work up to 23 hours old is settled in later proofs instead of being skipped.
  - A settlement proof the network cannot accept no longer holds up the ones after it: it expires, or `POST /v1/proofs/discard` drops it.
- Wallet files: Hive and `qsdmcli` refuse a file that asks for more than 10,000,000 password rounds, which could keep them busy for hours. QSDM wallet files use 600,000.
- Libraries: parse5 8.1.1, axios 1.23.0, DOMPurify 3.5.0 and semver 7.8.6; for the build only, tar 8.2.1, domutils 4.1.2, css-what 8.1.0 and http-cache-semantics 4.3.0. Release builds use Node 22.24.0.
- Linux tar.gz: the build now compares the finished archive with the packaged app, file by file.
- Native programs: `qsdmcli`, the miner, the Edge agent and Edge control are built from this release's source; the wallet host, the CUDA solver and the Edge GPU helper are the same files as in Hive 1.4.30. The browser wallet extension stays 0.6.1.

## [1.4.30]

- Website and link messages: Hive signs plain text only. It refuses any other message before its own approval window opens and tells the site the reason. QSDM Account sign-in and wallet-link messages and game link codes are signed as before.
- The `qsdm-hive://sign-message` link is retired and does nothing. Sky Fang links are accepted only from the Sky Fang site.
- While the signed release feed says this Hive must be updated, Hive also refuses website signing and CELL sends.
- Settings > Wallet now fits on one page; Create, Restore and Import open in their own window.
- `qsdmcli wallet sign` refuses the signing bytes of a QSDM transaction or action and names the command that signs it. New `--raw-digest` and `--text` flags (`--text`: sign only plain text, under the rules above).
- Native programs: `qsdmcli` and the miner are built from this release's source; the wallet host, the CUDA solver and the Edge programs (1.3.7) are the same files as in Hive 1.4.29. The browser wallet extension stays 0.6.1.

## [1.4.29]

- Bug Bounty row: hunters with equal CELL totals share a place ("1, 1, 3"), as on the qsdm.tech bounty page, and the medal follows the place. Every tied hunter is shown, so a hunter tied with 3rd (or with 10th on the all-time list) is no longer left out. Tied hunters are listed by who was paid first in the period, then by address. The prize column shows the equal split for ties, for example "750 CELL each" (#303 and the tie-split change).
- Libraries: React Router 7 (react-router-dom 7.18.3, was 6.30.6). Updates within their ranges: ws, node-forge 1.4.4, http-proxy-middleware 2.0.12, terser 5.51.4 and tar 7.5.24; websocket-driver 0.8.3 and minimatch 11.0.10; the build scripts use rimraf 6 (#304); cross-spawn 7.1.2 (#286).
- Tokens: `qsdmcli wallet sign-token-tx` signs QSDM-20 token transactions with the network fee of 100 dust (0.000001 CELL, burned) by default and refuses a lower fee, which the network would refuse from block 1,400,000 (#312).
- Native programs: `qsdmcli` and the miner are built from this release's source; the wallet host, the CUDA solver and the Edge programs (1.3.7) are the same files as in Hive 1.4.28. The browser wallet extension stays 0.6.1.

## [1.4.28]

- Signing: when a message names its website on an `Origin:` line, as the QSDM Account sign-in and wallet-link messages do, Hive signs it only when that website asks. A QSDM Account message must name exactly one website. Other messages are signed as before.
- QSDM Account sign-in and wallet-link requests show a plain "Sign in to QSDM Account" / "Link wallet to QSDM Account" approval that says it cannot send CELL.
- Browser wallet extension 0.6.1: "Sign in to QSDM Account" on the welcome page replaces "Continue with Telegram", which led to a sign-in that is turned off. The extension makes the same website check before it opens an approval window.
- Updates: the signed release feed can carry `min_supported_version` and `rollout_percent`. A normal release keeps older Hives mining; only a security release blocks them. With a rollout below 100%, automatic update checks offer the new version to that share of installs, chosen by a random install ID that stays on the computer and is never sent. A check the user asks for, a security release and a Hive below the minimum are never held back.
- Website wallet requests: when a request from a website fails for an unexpected reason, the website gets a general message; the details stay in the Hive log (#279).
- Tests: end-to-end tests drive the real app (launch, create wallet, wallet switch, Recent transactions, Bug Bounty row). The test mode is ignored by packaged builds.

## [1.4.27]

- Tasks: Hive starts a task only when the QSDM task catalog lists it, and then builds the task's runner itself. It never downloads task code: there is no fallback to a `main.js` from IPFS or Arweave. The runner is built again on every start, so an old file in `executables/` never runs. When the catalog cannot be read, the start stops with "The QSDM task catalog is unavailable; try again."; a task the catalog does not list stops with "This task is not in the QSDM catalog." (#263).
- Task files: a task ID, program ID or metadata ID from the network becomes a file or folder name only when it is one plain name, and every path built from it must stay inside its folder. This covers the task's runner, its folder and log, the task and metadata caches, the log folder Hive opens, the folder removed when a task is archived and the migration folder (#263).
- Task thumbnails: Hive fetches them only over HTTPS, with certificate checks on, and a redirect may not leave HTTPS. A download stops after 15 seconds or 5 MiB (#263).
- Connected sites: an error reply from the Hive wallet to a web page no longer contains local file paths (they read `<path>`) and is at most 300 characters long. Hive's own log keeps the full error (#263).
- Libraries: Electron 43.8.12 (was 43.1.1), axios 1.21.1, DOMPurify 3.4.18, React Router 6.30.6, js-yaml 4.3.2, ip-address 10.7.6, basic-ftp 6.2.6 and other updates. Express 4.22.3 is now a declared dependency of Hive's main process (#265).
- Native programs: `qsdmcli` and the miner are built from this release's source; the wallet host, the CUDA solver and the Edge programs (1.3.7) are the same files as in Hive 1.4.26.

## [1.4.26]

- Wallet switch: after a switch, Hive never shows or sends with the previous wallet. Balances are kept per address, and every wallet screen reloads when the active wallet changes. Each send carries the address the screen showed. If the active wallet changed, Hive refuses the send with "The active wallet changed. Check the amount and send again." Switching is refused while a send is in progress (#254).
- **Recent transactions** in Settings > Wallet, for the active wallet. Hive logs its own sends per wallet in `hive-signer/wallet-sends/<address>.json` (transaction ID, recipient, amount, fee and time; no secrets). A send shows as Pending at once, then Confirmed or Failed. Once the network serves `GET /wallet/history`, Hive merges that history in, with received transactions and a **Mining rewards** view. Until then it links to the explorer for older and received transactions. A row opens the transaction in the explorer, and **Load more** shows older ones (#254).
- **QSDM Bug Bounty** row at the top of the task list. It is information, not a task. It links to the private GitHub report form, the published advisories, the rules and the leaderboard. It shows the active wallet's bounty total, this month's top 3 and the all-time top 10 (#250).
- Miner settings: the miner now reads `miner.toml` with CRLF or lone CR line endings. An older Hive could leave a lone CR in that file, and mining stopped with `toml: ... control characters: '0x0d'`. Hive now writes `miner.toml` with LF only, and rewrites a file that has CRs, keeping a `.bak` copy (#253).
- When the miner fails to start, Hive shows that start's own error from the task log, with secrets removed, instead of an old `miner.log` tail (#253).
- A PC without an NVIDIA GPU no longer starts the miner. Hive says "This PC has no NVIDIA GPU. QSDM mining needs one." (#253).
- Enrollment: while a miner runs, Hive checks its enrollment every 30 seconds. From block 1,190,000 the chain removes "Use mining earnings" enrollments whose bond has not filled in 60,480 blocks. When that happens, Hive enrolls again with your saved choice ("Use mining earnings" or "Lock CELL now") and restarts the miner. Without a saved choice, it stops the miner and says why. It never locks CELL you did not choose to lock (#253).
- Start readiness respects `fully_bonded`: a miner whose "Use mining earnings" bond is still filling can start with an empty wallet (#253).
- The two miner tasks no longer send a signed "stop" transaction when they stop. It used a wallet nonce for nothing. Other tasks still send it (#253).
- Rate limits: when the network answers HTTP 429, Hive waits as long as `Retry-After` says and sends the request again, at most 60 seconds in total. Every request to that server waits together. A resent transfer cannot spend twice: the network refuses a repeated nonce (#253).
- Updates: a **Restart to update** banner replaces the window that forced an update. When a release allows this version (`min_supported_version`, below), Hive keeps working, mining included, until you restart. Actions that need the new version say "Restart to update" and offer the button (#253).
- Release manifest: the signed manifest may carry an optional `min_supported_version`. A Hive at or above it keeps working; below it, Hive is blocked as before. Without the field, Hive must match `version` exactly, as before. Hive 1.4.25 and older ignore the field (#253).
- `qsdmcli` (bundled in Hive): with `--force`, the keystore and the recovery words go to a new owner-only file (0600 on Linux and macOS), which then replaces the target. The old file's mode and links never carry over. A symbolic link, a directory or a file with more than one hard link at the target is refused, and the messages print the file's real mode. This covers `wallet new`, `wallet export-recovery --out` and `wallet enable-recovery` (#252).
- Native programs: `qsdmcli` (#252) and the miner (#253) are built from this release's source; the wallet host, the CUDA solver and the Edge programs (1.3.7) are the same files as in Hive 1.4.25.

## [1.4.25]

- Several wallets in one Hive. **Create**, **Import** and **Restore with 24 Words** now ADD a wallet; they never replace or delete one. Up to 1.4.24, importing or restoring a wallet replaced the active wallet and kept the old one only as a `wallet.json.bak-<time>` file. Settings > Wallet lists every wallet with its name and address, marks the active one, and has **Use This Wallet**, **Rename** and **Remove**. With a wallet already in Hive, a new one becomes active only when **Switch to the new wallet now** is ticked. The QSDM Miner, the QSDM Pool Miner, Transfer and connected sites use the active wallet; switching is refused while a miner task runs. **Remove** needs the full address typed again, cannot remove the active wallet, and moves the wallet's files to a trash folder instead of deleting them. Each wallet keeps its own OS-protected passphrase entry.
- On first start, Hive copies the existing wallet into the new wallet list without changing the active wallet, and offers wallets that an older Hive set aside (`wallet.json.bak-<time>`) under **Recovered wallets** with an **Add Back** button (with their saved passphrase entry, when one was kept beside them).
- Restoring a wallet that is already in Hive with its 24 words (for example after a forgotten passphrase) renews only that wallet's passphrase entry and keeps its previous files beside it.
- Task list: without the chain catalog (for example while QSDM Core restarts), Hive lists only tasks a user can run (#239).
- Native programs: `qsdmcli` and the miner are rebuilt from this release's source (golang.org/x/crypto 0.59.0, #242); the wallet host, the CUDA solver and the Edge programs (1.3.7) are the same files as in Hive 1.4.24.

## [1.4.24]

- Pool mining (PULSE): a new task, **QSDM Pool Miner**, mines with the QSDM pool at [qsdm.tech/pool](https://qsdm.tech/pool) with one Start button. The first start unlocks the wallet, enrolls the GPU if needed, and asks once to join the pool (rewards collect in an escrow nobody can spend, the network pays every block, 1% pool fee, capped by the network at 3%; leave at any time and take unsettled rewards back after about a day). Later starts are one click. Before the network's PULSE rule is active (block 1,210,000), the task says so and mines solo. If the pool cannot be reached for 5 minutes, it mines solo and returns to the pool by itself. Only one miner task runs at a time.
- The QSDM Miner task gains an optional "QSDM pool (PULSE)" panel (off by default) with join, leave and reclaim; solo mining stays the default.
- Native programs: `qsdmcli` (new `wallet sign-pulse-action` for pool join, leave and reclaim) and the miner (`qsdmminer-console`, pool mode with per-share receipts) are built from this release's source. The wallet host, the CUDA solver and the Edge programs (1.3.7) are the same files, byte for byte, as in Hive 1.4.23.

## [1.4.23]

- Browser wallet extension: the extension files that Hive carries for its install flow are now version 0.6.0, the version on the download page (Hive 1.4.22 carried 0.5.1).
- Native programs: unchanged. Hive 1.4.23 carries the same `qsdmcli`, wallet host, miner (`hive-v1.4.18`), CUDA solver and Edge programs (1.3.7), byte for byte, as Hive 1.4.22.
- macOS: Hive now builds and runs on macOS 12 (Monterey) or newer, on Intel and Apple silicon Macs, as one universal app (`npm run package` on a Mac: a `.dmg` and a `.zip`). On a Mac, Hive is the wallet and runs tasks; it does not mine. Mining and the GPU Edge Worker need Windows or Linux with an NVIDIA GPU, so the Mac app does not include the miner, Hive refuses to start either one on a Mac, and the Miner panel says so. The release build is signed with QSDM's Apple Developer ID and notarized by Apple, so it opens with a double-click; local and pull-request builds are signed ad hoc (the first time, right-click QSDM Hive and choose **Open**, or on macOS 15 and newer **Open Anyway** in System Settings > Privacy & Security). It does not update itself: a Mac build checks its version against the signed Linux release and links to the download page when a newer version exists. The browser-wallet bridge is not available on a Mac yet.
- Task upgrades: when a task points to a newer version (`migrated_to`), Hive offers or follows that version only if it belongs to the same task manager, and stops when the pointers lead back to a version it has already seen, instead of following them without end. The chain itself has refused any other migration since node release rc1110 (12 November 2026; in every block from height 1,150,000).
- Crash records and diagnostics: when part of Hive crashes, Hive writes a short record, with the secrets it can find removed, to a `diagnostics` folder in its application-data directory and sends nothing. **Save a diagnostics report…** in the Hive tray icon's menu saves one text file with those records, Hive's current log and basic version, system and graphics details, to attach to a support request.
- qsdm.tech outages: when an update check fails, Hive keeps working with the last signed release envelope it verified, after checking it again in full, until that envelope's `expires_at`. Hive ignores an envelope older than one it has already verified.
- Miner enrollment: one GPU can back only one active enrollment. Up to 1.4.22, Hive made a new node ID after a Windows reinstall, a new PC name, a lost `.qsdm` folder or another wallet, and the chain refused the GPU's second enrollment with `gpu_uuid already bound to an active enrollment`. Hive now reuses the existing enrollment: when the wallet Hive holds owns it, Hive copies its miner files to backups first and then writes that enrollment's node ID and key into them; when another wallet owns it, Hive shows a clear error that names the enrollment.

## [1.4.22]

- Proof-of-Entanglement parents: CELL transfers now sign the node's two newest committed transactions as `parent_cells` (from `GET /api/v1/chain/parents`, or the newest successful receipts on nodes that predate that route) instead of an empty list. Validators accept these parents today and will require them once the network's PoE activation height is reached. If the node refuses a transfer's parents (HTTP 422 `proof-of-entanglement`), Hive signs it again at the same nonce with fresh parents. A node that cannot supply parents still gets an empty list, which works until activation.
- Miner enrollment: the enroll dialog now states the real unbonding period after unenrollment, 201,600 blocks (about 23 days at the 10-second block time), instead of "7 days". The re-enroll error for a miner that is still unbonding uses the same figure.
- Local task server: the legacy task server on port 30017 has no authentication and now listens on 127.0.0.1 only, not on every network interface. Hive and the tasks it starts reach it on 127.0.0.1 as before.
- Paid task work is paused, so the "Proof" button next to the RPC status (a fund, start, stake, submit and claim self-test) always failed with "Proof failed". It is now hidden unless the operator sets `QSDM_ENABLE_LOCAL_SIGNED_LOOP=1`.
- Release signing is unchanged from 1.4.21: Hive trusts only the v2 release key (key_id `4081bf2c...`), pinned in `QSDM/deploy/release-trust/qsdm-hive-release-key-v2.json`, and updates from `https://qsdm.tech/downloads/hive-v2/`. That file holds the real v2 public key, not a placeholder. Because the key and channel are unchanged, Hive 1.4.21 can update to 1.4.22 through its normal signed updater once 1.4.22 is published to hive-v2.
- Release tooling: the publish scripts and the release-feed check now pin the v2 key and the hive-v2 channel instead of the rotated v1 key.

## [1.4.21]

- Automatic miner operator signing: public QSDM mining only accepts proofs carrying an ML-DSA-87 `operator_sig` from the enrollment owner's wallet. When the Hive wallet is unlocked, Hive now starts the packaged `qsdmminer-console` with `--operator-keystore=<Hive signer wallet.json>` and `--operator-passphrase-file=<Hive's per-launch passphrase file>`, so miners no longer need the manual `operator_*` setup in `miner.toml`. `miner.log` reports `operator_signature = enabled (<Hive wallet address>)`.
- Precedence: the miner gives command-line flags priority over `miner.toml`, so Hive's wallet signs whenever it is unlocked (it is the enrollment owner and reward address by construction). Existing `operator_keystore_path` / `operator_passphrase_file` lines are never edited; they are used only while the Hive wallet is locked and only if they point at the same wallet. A separately saved operator passphrase file is no longer needed.
- Fail closed: if nothing can sign, Hive does not start a miner whose proofs would be rejected. Starting the miner shows "Unlock your QSDM wallet in Hive to mine." and the Miner panel shows the operator-signing state.
- Secret hygiene: only file paths reach the miner command line. Miner output, the launch command and startup error log tails pass through a redactor for labelled HMAC keys, passphrases, private keys and long hex key material before reaching `task.log` or error dialogs.
- Diagnostics: Hive records (without secrets) whether it launched the miner with operator signing and reports in the task log when it adopts a miner process it cannot confirm is signing. If the miner cannot open the signing key at startup (exit code 2), the error now says how to fix it.
- Release-signing key rotation: Hive 1.4.21 trusts a new ML-DSA-87 release key (v2) instead of key `10ab9c57...` and reads its signed release from a separate channel, `https://qsdm.tech/downloads/hive-v2/` (`qsdm-hive-release-windows-v2.json` / `qsdm-hive-release-linux-v2.json`, with that directory's `latest.yml` / `latest-linux.yml` and installers). The v1 files under `/downloads/` stay as they are, so Hive 1.4.20 keeps working until its signed manifest expires; moving from 1.4.20 to 1.4.21 is a one-time manual install from the download page. The trust root is `QSDM/deploy/release-trust/qsdm-hive-release-key-v2.json`, which pins the v2 public key (key_id `4081bf2c...`); a production main bundle is refused if that file is ever a placeholder, and a build that contains one fails closed.
- New QSDM brand (visual only): the app, installer, taskbar, tray and window icons use the QSDM "lattice hive" mark, and in-app QSDM logos use it too. CELL balances show the CELL coin. Colours, cards and buttons follow qsdm.tech (dark navy, teal, gold), with Outfit for text and IBM Plex Mono for amounts, addresses and IDs. Both fonts ship inside the app under the SIL Open Font License, with no font CDN. The Miner panel, wallet, sidebar balances and the update-required screen use the new layout. IPC, miner launch, signing, release verification, the updater and network endpoints are unchanged.

## [1.4.17]

- Chrome Web Store compatibility: the store listing is assigned a different extension ID than the manually loaded Chromium build, and the ID pinned in Hive's native-messaging allowlist did not match it. Store installations were therefore absent from the native host's `allowed_origins`, and Chrome refused every connection, so balance, receiving address, and transfer controls could not reach the wallet.
- Verified pinning: the store extension ID is now asserted against its published value rather than only its shape, so a future edit fails the test instead of silently disconnecting store users.
- Manual installs were unaffected and remain so; the Chromium archive keeps the pinned identity Hive already trusted.

## [1.4.16]

- Earlier update detection: Hive registers updater listeners and begins the signed release check before wallet, task, and Core bootstrap can delay it.
- Honest forced-update status: when Electron cannot offer the required installer, Hive stops showing a false downloading state and presents the verified manual installer path instead.
- Release visibility: the new application version ensures installed `1.4.15` clients can detect, download, verify, and install this release.

## [1.4.15]

- Recovery identity safety: Hive verifies that the active signer matches the selected legacy keystore before asking where to save recovery words.
- Defense in depth: `qsdmcli wallet enable-recovery` independently rejects an unexpected wallet address before creating words, submitting a capsule, backing up, or replacing the keystore.
- Migration assurance: Regression coverage proves that a signer mismatch leaves the legacy wallet and filesystem unchanged.

## [1.4.14]

- Existing-wallet recovery: Legacy QSDM wallets can opt into a new 24-word recovery phrase without changing their ML-DSA address, CELL balance, stakes, or tasks.
- Encrypted recovery: Hive encrypts the existing private key locally and QSDM Core stores only the signed, opaque recovery capsule needed to restore it on another machine.
- Guided migration: Wallet settings can enable recovery after one JSON-and-passphrase confirmation, and the restore flow accepts the recovery phrase plus a new local passphrase.
- Release consistency: Hive packaging now rejects mismatched application and runtime versions before producing Windows or Linux artifacts.

## [1.4.13]

- Persistent system tasks: QSDM system tasks no longer stop when their Hive bounty is empty.
- Edge Worker reliability: CPU, GPU, and RAM workers stay active while sponsor pools are unfunded and retry when funding becomes available.
- Hosted task safety: ordinary hosted tasks still stop and remain blocked when their bounty cannot cover another round.

## [1.4.12]

- Mandatory updates: Hive checks one second after startup and every 30 minutes, then retries temporary failures after one minute.
- Visible installation: approved releases always reach the version gate and dashboard, bring Hive forward, and show a foreground **Update and Restart** prompt after installer verification.
- Reliable listeners: each update subscriber now removes only its own callback, so onboarding, notifications, and settings cannot silence one another.
- Exact-version policy: required security releases download automatically; the obsolete user switch that could appear to disable mandatory updates has been removed.

## [1.4.11]

- Browser transfers: CELL sends from the QSDM Wallet extension and web account dashboard are serialized so simultaneous approvals cannot reuse one wallet nonce.
- Pending blocks: Hive recognizes QSDM Core's pending-transaction HTTP 409 response, waits for the committed nonce to advance, rebuilds the envelope, and retries safely.
- Clear recovery: A nonce that remains occupied now produces a bounded, actionable message instead of a raw Axios HTTP 409 error.

## [1.4.10]

- Account access: Hive Wallet settings and the browser-extension popup now open the trusted QSDM Account dashboard directly.
- Provider clarity: Wallet onboarding shows only sign-in methods enabled in production; email stays hidden until outbound email delivery is configured.
- Browser QA: Acceptance coverage verifies the popup Account destination and captures the compact wallet surface.

## [1.4.9]

- Wallet dashboard: The QSDM Wallet extension can show the active Hive wallet, copy its address, refresh its live CELL balance, and request wallet-to-wallet transfers.
- Account dashboard: A signed-in QSDM Account can display the active local Hive wallet and request the same visibly approved CELL transfer without receiving wallet secrets.
- Transfer safety: Internal extension transfers require the exact recipient and amount to be approved in Hive; the extension remains unable to request arbitrary message signatures.
- Stable refresh: Balance updates retain the last verified address and balance instead of briefly blanking the wallet after a transfer.
- Browser QA: Acceptance coverage now exercises extension and account dashboards on desktop and mobile without broadcasting real CELL.

## [1.4.8]

- Browser wallet distribution: Hive now authorizes the Chrome Web Store and separately signed interim CRX identities alongside the pinned development and Firefox identities.
- Interim installation: Linux Chromium and enterprise-managed Chromium can use the public CRX while browser-store review is pending.
- Release safety: The CRX packer validates the protected signing key, removes localhost development access, strips cross-browser manifest fields, and emits a self-update feed.

## [1.4.7]

- Web wallet: qsdm.tech can connect to the active Hive wallet, display its public address and balance, and request an explicitly approved CELL transfer without receiving wallet secrets.
- Browser support: The QSDM Wallet extension now ships reproducible universal, Chromium, and Firefox packages with stable browser identities.
- Native bridge: Hive registers separate least-privilege native-messaging manifests for Chrome, Edge, Brave, Chromium, and Firefox on Windows and Linux.
- Restart reliability: Browser requests reload the authenticated local broker state once when Hive restarts, avoiding stale-port failures while preserving bounded timeouts.
- Transaction precision: Browser transfers enforce QSDM's eight-decimal CELL precision before Hive presents the approval prompt.

## [1.4.6]

- Wallet recovery: New QSDM wallets can be restored from 24 checksum-protected recovery words while retaining their ML-DSA-87 address.
- Safer custody: Recovery material is encrypted separately inside the QSDM keystore and never passed through command-line arguments or application logs.
- Wallet management: Hive can create, restore, and export recovery-enabled wallets, and clearly identifies legacy JSON-plus-passphrase wallets.
- Compatibility: Existing wallets continue to work unchanged; moving a legacy wallet to recovery words requires creating a new wallet and transferring its assets and task ownership.

## [1.4.5]

- Windows updater repair: Packaged Hive now always includes the trusted generic updater configuration required by `electron-updater`.
- Release validation: Windows builds reject a missing or altered updater URL and verify that the same configuration is embedded inside the final NSIS installer.
- Upgrade path: Hive 1.4.4 remains immutable but is superseded; affected older Windows installations require this one verified manual upgrade before automatic updates can resume.

## [1.4.4]

- Stake confirmation: Hive now verifies signed task actions against the same main QSDM Core that accepted them before consulting a local validator or home-gateway fallback.
- Sync resilience: A reachable but lagging validator can no longer make a confirmed stake appear missing or prompt the user to stake repeatedly.
- Release validation: Linux and Windows packaging gates now exercise endpoint selection and native stake-state regression tests.

## [1.4.3]

- Capacity reporting: Mother Hive now distinguishes each Agent's offered CPU, GPU, and RAM capacity from Relay per-job safety limits.
- RAM sharing: Agent RAM advertisements can represent the configured percentage of real system memory instead of being capped at one GiB.
- Relay clarity: Edge Control shows the real RAM amount next to its percentage and labels CPU/GPU controls as per-job allowances.
- Bundled tools: Windows and Linux packages include QSDM Edge Agent and Edge Control 1.3.7 with the corrected aggregate-capacity model.
- Security: Updated the Go support modules to include the fix for GO-2026-5970 in `golang.org/x/text`.

## [1.4.1]

- Multi-Hive Relay: One local Relay can now serve several named QSDM Hives with separate, revocable credentials.
- Tenant isolation: Jobs, request IDs, cancellation, receipts, payout bindings, settlement proofs, and acknowledgements are isolated per Mother Hive.
- Safer revocation: Revoking one Hive cancels its unfinished work without disconnecting other Hives or Agents.
- Pairing UX: Edge Control creates `QSDM-EDGE-3` codes and shows every paired Hive; Hive displays the paired name and identity.
- Compatibility: Existing single-Hive Relay setups continue through the legacy tenant while operators migrate to named pairing codes.

## [1.4.0]

- Unified wallet: The active wallet in Hive is now presented as the user's single QSDM account across Hive and connected websites; the extension never creates or stores a second wallet.
- One-time setup: Hive automatically registers its secure browser bridge for the current Windows or Linux user without administrator access or manual extension-ID configuration.
- Stable identity: The bundled Chromium extension has a pinned ID, and Hive validates that ID before registering the native host.
- Website connections: The extension popup shows the current site and supports direct connect or disconnect, while Hive retains exact-origin permissions and separate approvals for signatures and CELL transfers.
- Package hardening: Hive bundles only the browser extension runtime, security notes, and diagnostic registration helpers instead of old archives and test assets.

## [1.3.99]

- Browser wallet: Added the QSDM Hive Wallet extension and a localhost-only, authenticated wallet-provider broker for permissioned website connections and transaction approvals.
- Wallet security: Browser code never receives or stores the QSDM keystore or passphrase; Hive retains signer custody and uses OS-protected local secret storage.
- Wallet recovery: An unreadable OS-protected passphrase is quarantined without deleting the keystore, Hive continues starting, and the existing wallet can be unlocked with its passphrase without re-uploading the JSON file.
- Native messaging: Bundled the QSDM browser native host and provider assets with Windows and Linux packages so installed Hive releases can serve the extension without source-tree dependencies.
- Developer runtime: Added an Electron 43-compatible CommonJS bootstrap for TypeScript path aliases during local development.

## [1.3.98]

- Linux release validation: Configure Electron's packaged `chrome-sandbox` helper with the required root ownership and setuid permissions in CI before running the hidden renderer smoke test. Sandbox enforcement remains enabled.

## [1.3.97]

- Runtime security: Upgraded the embedded desktop runtime from end-of-life Electron 23 to supported Electron 43.1.1, with Node 22.12+ and electron-builder 26.15.3 as the release baseline.
- Dependency security: Removed legacy `web3.storage`, `localtunnel`, AWS SDK v2, and browser crypto compatibility paths; the complete Hive and packaged-runtime graphs now pass a live audit against the official npm registry with zero advisories.
- Network safety: Legacy local-tunnel setup now fails closed and leaves public reachability to the QSDM home or canonical gateway instead of installing an unmanaged tunnel client.
- Sandbox compatibility: Migrated user-selected branding paths to Electron's preload-only `webUtils` API and aligned controller event types with current Electron definitions.
- Release validation: Windows and Linux workflows now launch the packaged renderer and require a mounted React root plus the sandboxed preload bridge before uploading artifacts.
- Release operations: Authenticode signing remains explicitly opt-in through `SIGNPATH_ENABLED=true`, while QSDM-native ML-DSA release verification remains mandatory.

## [1.3.96]

- Release integrity: Hive now authenticates atomic Windows and Linux release envelopes with a pinned QSDM ML-DSA-87 public key.
- Update safety: Updater metadata and downloaded installers must match the signed filename, platform, size, SHA-256, version, and validity window before installation.
- Release operations: Added offline-key initialization, deterministic manifest signing, immediate signature verification, and fail-closed publisher gates for both platforms.
- Version policy: Exact-version enforcement now derives its approved version only from an authenticated QSDM release manifest.

## [1.3.95]

- Release channel: Publishes Windows 1.3.95 on an isolated manifest; automatic updates remain disabled until the manual transition after SignPath publisher approval.
- Packaging: Host-native builds now rebuild bundled tools, reject stale miner or Edge versions, and block partial direct Electron publishing.
- Runtime cleanup: Removed the disabled Grok browser-automation flow and its obsolete native `sleep` dependency chain.
- Mother Hive federation: Added expiring QSDM-EDGE-2 HTTPS invitations with derived credentials, random offer IDs, immutable context validation, workload allowlists, and automatic one-time migration away from permanent legacy federation credentials.
- Mother Hive recovery: Expired or damaged Relay pairings can always be disconnected and replaced.
- Release alignment: Bundles Edge Control and Agent 1.3.5 and publishes matching Windows/Linux metadata.
- Website: Fixed narrow-screen header and hero overflow and aligned active product documentation with the shipped versions.

## [1.2.1]

- Task Upgrades: Allow upgrading tasks even with low balance if the previous version is still staked.
- VIP Status: Automated adjustments based on real-time VIP token balance.
- Task Fetching: Improved reliability when remote servers are temporarily unavailable.
- UI Enhancements: Fixed notification tray overlaps and ensured version number visibility on all window sizes.
- Onboarding: Refined UI for a smoother initial setup.
- Metadata Source: Updated task metadata sourcing for better availability.
- Zoom Level: Enforced consistent zoom level across the app.

## [1.2.0]

- Notifications: Introduced a modernized notification style with improved spacing.
- Rewards Distribution: Enhanced logic for more reliable task rewards distribution.

## [1.1.5]

- Task Extension Helper: Introduced a tool for quick and secure retrieval of API keys, starting with support for Yifojjeth tasks.

## [1.1.4]

- Bonus Task View: Added a dedicated view for ended Bonus task seasons.
- KPL Balances: Enabled vertical scrolling for extensive KPL token lists.
- Markdown Support: Task descriptions now support Markdown formatting.
- VIP Theme Fixes: Corrected thumbnail shadow issues in VIP theme.

## [1.1.3]

- Orca Logs: Optimized to reduce log file size by saving only key logs.
- Wallet Display: Active wallet now expands by default for better visibility.
- Network Tunneling: Auto-enforced for secure connections during networking features.
- KPL Tokens: Implemented fallback display for tokens without metadata.
- Memory Logging: Added logging for memory usage to aid in testing and optimization.
- Task Variables: Enabled auto-save in the background.
- UX Enhancements: Improved token item interactions and redesigned the Claim Rewards button with a glowing animation.

## [1.1.2]

- Task Upgrade Flow: Streamlined UI for upgrading tasks.
- Extension Repair: Simplified process to restore proper variable pairings in tasks.
- Onboarding: Rolled out improvements for a smoother user experience.
- VIP Theme: Fixed notification contrast issues.
- Alerts: Prevented duplicate executable modified alerts.
- KPL Rewards: Adjusted UX for clearer display of miner rewards.

## [1.1.1]

- Notifications: Resolved missing titles in external notifications.
- Orca Enhancements: Improved installation process and status detection for Mac and Linux users.
- RPC Status Widget: Redesigned for clarity and consistency.
- Onboarding Flow: Polished for a better first-time experience.
- UI Touch-ups: Various subtle improvements across the app.

## [1.1.0]

- ORCA Add-on: Introduced a sandboxed environment for secure task execution.
- VIP Skin: Launched an exclusive app skin for VIP users.
- Notifications: Enhanced layout for externally triggered notifications.
- Staking Banner: Added a bottom banner for Haji.ro staking updates.
- UI Fixes: Polished various elements for improved user experience.

## [1.0.4]

- Task States: Implemented caching to reduce RPC node load.
- Bonus Task: Prepared groundwork for a new Bonus Task feature.

## [1.0.3]

- KPL Rewards UX: Adjusted progress bar for clearer reward distribution.
- Banner State: Made bottom banner state persistent across sessions.
- Task Restart: Added a restart option for faulty tasks.
- Animations: Introduced subtle animations for smoother interactions.

## [1.0.2]

- Stake Modal: Fixed predefined stake value issue.
- CELL Balances: Displayed dollar values using CoinGecko API with caching.
- Rewards Bar: Resolved negative value display and added "Reconnecting" state.
- Responsiveness: Improved layouts for various window sizes.
- Navbar Layout: Fixed misalignment issues for new users.

## [1.0.1]

- Migration Flow: Enhanced UX for users with CELL tokens but insufficient KPL balance.
- Bug Fixes: Resolved issues with node initialization, referral banner, and balance display.
- UI Updates: Removed token launch counter widget and re-added task search filters.
- Network Switch: Enabled mainnet switch for ready users.

## [1.0.0]

- Mainnet Migration: Transitioned Desktop Node to mainnet, including token migration and vesting.
- Transaction Checks: Added confirmation checks for staking, unstaking, and claiming.
- Task Visibility: Restored switch to show/hide non-verified tasks.
