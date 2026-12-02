# Community security review

> [!IMPORTANT]
> **This is not an independent professional audit.** QSDM's security review is
> open and community-led: anyone may review the code, rebuild the release and
> report what they find. The people who take part are not hired, vetted or
> supervised by an audit firm, they do not cover the scope systematically, and
> nobody signs off on the result. **No independent security audit of QSDM has
> been completed.** A professional audit remains welcome; see §9.

On 17 October 2026 the owner decided to run an open, community-led review with
a [bug bounty](BUG_BOUNTY.md) in place of engaging a paid external audit firm,
and to keep the single block producer for now. This page publishes the review
scope, shows how to rebuild the exact binary the network runs, gives a
checklist per component, explains how findings are handled, and keeps a public
review log.

## 1. What this program is

| | |
|---|---|
| What it is | A published scope, a reproducible build, per-component checklists, a private reporting channel, a bug bounty and a public log of every review and finding |
| What it is not | An audit. There is no engagement letter, no guaranteed coverage, no auditor opinion and no attestation by a firm |
| Who can take part | Anyone. Reviews can be anonymous |
| How to report a vulnerability | Privately, as described in the [bug bounty](BUG_BOUNTY.md#1-how-to-report) and [`SECURITY.md`](https://github.com/qsdm-tech/QSDM/blob/main/SECURITY.md) |
| How to publish review notes | §6 |
| Rewards | CELL tiers up to 20,000 CELL and a 50,000 CELL pool, confirmed by the owner on 17 October 2026, plus monthly top-3 prizes of 1,000, 500 and 250 CELL; paid by signed transfers from the bug bounty wallet, which the owner refills from mined CELL and which is also the network's Security fund from block 1,210,000; never minted. Every payout is on the [bounty board](https://qsdm.tech/bounty.html) ([bug bounty §5](BUG_BOUNTY.md#5-rewards)) |

## 2. Review scope

The scope is the one prepared for an external audit in October 2026, reused
unchanged for community review.

### 2.1 Review target

| | |
|---|---|
| Release | `hardened-legacy-20261202-d7ffcd4-hl2-edge-go12611-ids-pqe-qsdm20`, live since 1 December 2026, 22:07 UTC. The full-node release `fullnode-qsdm20` on GitHub carries the same `qsdm` |
| Source commit | `8d7b159` (proposed review commit). The scope was prepared for release `hardened-legacy-20261016-d7ffcd4-hl2-edge-go1269-ids-pqe` at this commit |
| Go module | `src/` in the review export (`QSDM/source/` in the public repository) |
| Size | About 145,000 lines of non-test Go in total; the core review set (ranks 1–7 below) is about 45,000–55,000 lines |

> [!NOTE]
> The public repository's `QSDM/source/` tree is older than the review commit,
> and the release build tooling is not in it yet. Publishing the review commit
> together with its build and follower-release tooling is the first entry
> (R0) in the [review log](#7-review-log). Until that entry is marked done,
> review the public tree and say which commit you reviewed.

### 2.2 Components, ranked by risk

| Rank | Component | Why it matters | Where to start (Go packages and files) |
|---|---|---|---|
| 1 | **Consensus and block authentication**: BFT signing; block, certificate and evidence signatures; producer transition and allowlist; height gates | Forgery or fork of the chain | `pkg/chain`: `bft_sig.go`, `bft_signer_key.go`, `bft_executor.go` (`checkInboundAuth`), `block_sig.go`, `pol_sig.go`, `evidence*.go`, `producer_transition.go`, `block_external_authz.go`; `pkg/producerpolicy/transition.go`; wiring in `cmd/qsdm/main.go` |
| 2 | **Wallet and transaction signatures** (ML-DSA-87), keystore, recovery phrase, account login | Theft, signature malleability, key derivation | `pkg/crypto/dilithium_circl.go`; `pkg/wallet/wallet.go` (`VerifyTransactionData`); `pkg/chain/txsig.go`, `wallet_transfer.go`; `pkg/keystore`; `pkg/walletrecovery`; `pkg/account/wallet_login.go` |
| 3 | **Mining admission and rewards**: guard, durable proof store, payout ledger, invariants I1–I7, crash recovery, emission and supply | Inflation, double payment, liveness | `internal/legacymining` (`guard.go`: `Admit`, `Precheck`, `Freeze`; `guard_owner.go`; `ledger.go`: `PreSeal`, `OnDurableBlock`, `checkRewardsLocked`, `checkFunderLocked`); `internal/miningsvc`; `internal/hl1tail`; `cmd/qsdm/hl1_persist.go`, `hl1_replay.go`, `hl1_receipts_regen.go`, `failstop.go`; `pkg/chain/mining_reward.go`, `emission.go`, `dustfork.go` |
| 4 | **Mining protocol v2, attestation and enrollment admission** | Sybil enrollment, forged attestation, bond bypass, state-root divergence | `pkg/mining/enrollment` (`envelope.go`, `validate.go`, `admit.go`); `pkg/chain/enrollment_admission.go`; `pkg/api/follower_readonly.go`; `cmd/qsdm/hl2_enrollment.go`; `pkg/mining/pow/v2`; `pkg/mining/attest`; `pkg/mining/slashing` |
| 5 | **Edge relay settlement** and the relay-only rule | Payout theft or duplication, redirection of the ecosystem share | `pkg/edgepool` (`settlement.go`, `protocol.go`, `coordinator.go`); `pkg/chain/task_state.go`, `edge_relay_only.go`; `cmd/qsdm-edge-agent`, `cmd/qsdm-edge-control`, `cmd/qsdm-relay` |
| 6 | **Proof-of-Entanglement** parent rules | Consensus validity, history-lookup DoS | `pkg/poe/poe.go`; `pkg/chain/poe.go` (`checkWalletTransferParents`, `verifyBlockPoE`) |
| 7 | **Task actions and reserved IDs** | Hijacking built-in tasks, reward-ID spoofing | `pkg/chain/task_action_auth.go`, `task_catalog.go`, `wallet_transfer_admission.go`; `pkg/api/handlers_task_actions.go` |
| 8 | **Release build and provenance** | A binary that differs from the reviewed source | `hl1/build.sh`, `hl1/linux.sh`, `hl1/make-release.py`, `hl1/overlay-manifest.py`, `hl1/make-follower-release.py`, `hl1/verify-follower-release.py` |
| 9 (optional) | **P2P networking**, needed before validators are opened | DoS, eclipse | `pkg/networking` (`libp2p.go`, `bootstrap.go`, `reputation.go`, `ban_gater.go`) |

**Out of scope:** the dashboard UI, the Hive desktop app (except its wallet key
handling and update-signature checks, which the [bug bounty](BUG_BOUNTY.md#3-scope)
covers), the GPU miner kernels, the bridge and contract packages (not active on
the pilot), the release-signing infrastructure, the vendored
`wasmer-go-patched`, and the live servers. **Do not test against the live
network**; see the [rules of engagement](BUG_BOUNTY.md#2-rules-of-engagement).

### 2.3 Trust boundaries

| Boundary | Attacker-controlled side | What enforces it |
|---|---|---|
| Public HTTPS API | Any internet client | Reverse proxy; a fail-closed write allowlist on the producer (signed transfers, plus task actions and enrollment when switched on) |
| Mining submission | Miners, enrolled or not | The admission guard, per-owner limits, invariants I1–I7 |
| P2P (libp2p) | Peers | StrictSign pubsub, static bootstrap, reputation bans. The producer's P2P port (4001) is public since 2 November 2026, with connection, stream and block-request limits, and the producer drops transaction gossip |
| Block acceptance on followers | The producer and any gossip or HTTP source | Producer transition and signature, the signed-consensus gate, full re-execution, Proof-of-Entanglement |
| Block-maker schedule on full nodes | The schedule published on qsdm.tech/fullnode.html, or a file passed with `--producer-schedule` | The installer (`install-full-node.sh`, also with `--update-schedule`) takes a schedule only if it continues the node's own |
| Edge relay settlement | Relays, workers, Mother Hive | ML-DSA-87 settlement proof, authorized relay IDs in the task manifest, replay maps |
| Loopback-only services | LAN and internet | Edge control, the edge-agent relay, faucet, treasury signer URL and dashboard bind to loopback by default |
| Release supply chain | Module sources, distribution | Pinned image digest, offline module proxy, `-mod=readonly`, two-build bit identity, `SHA256SUMS` |

### 2.4 Threat model

| Adversary | Goal | Defences to test |
|---|---|---|
| A1 Remote client | Steal funds, forge or replay transfers, crash or stall the producer, exhaust disk | ML-DSA-87 verification, nonces, Proof-of-Entanglement, the write allowlist, request-size limits, fail-stop on storage errors |
| A2 Rogue or Sybil miner | Earn more than its share, be paid twice, spend another owner's quota, trip a global latch | The guard, durable de-duplication, per-owner buckets, operator-signature checks, the bond, I1–I7 |
| A3 Malicious peer | Make followers accept a forged or unsigned block, vote or certificate; flood gossip | Signed-consensus gates, producer transition, reputation bans, the block-request budget, and opt-in connection, stream and gossip limits ([P2P limits](P2P_LIMITS.md)) |
| A4 Rogue relay, worker or Mother Hive | Settle unpaid or duplicate work; redirect the ecosystem share | Settlement proof, manifest authorization, receipt root, replay maps |
| A5 Determinism tripper | Make two honest nodes compute different state | Integer-only emission and dust accounting, canonical encodings, height-gated rules, replay tools (`cmd/qsdm/hl1_replay.go`, `cmd/hl-audit`) |
| A6 Faulty or compromised producer | Over-issue, censor, rewrite history | Followers re-execute every block; the emission cap; the producer transition pins history. Censorship and reordering are accepted for the pilot |
| A7 Supply chain | Ship a binary that differs from the source | Pinned toolchain, offline module cache, reproducible builds, overlay manifest |
| A8 Key theft on a host | Sign as producer, relay or owner | File modes, key separation, the [producer-transition procedure](PRODUCER_TRANSITION.md), keys created offline with `qsdm-valkey`. No HSM: common HSMs do not support ML-DSA |

### 2.5 Payout-ledger invariants (I1–I7)

| # | Invariant |
|---|---|
| I1 | Each reward transaction matches its in-flight record (ID, nonce, amount bits, recipient, payload) |
| I2 | No reward ID is repeated or already paid |
| I3 | The sum of reward amounts is at most the schedule |
| I4 | The funder nonce advances by exactly k |
| I5 | Replaying funder-touching transactions gives exactly the funder balance, bit for bit; an unknown kind fails |
| I6 | The recipient is allowlisted |
| I7 | Every transaction in a local block belongs to an allowed family (funder heartbeat or reward, signed wallet transfer, signed task action, and signed `qsdm/enroll/v2` when enrollment is open) |

The central question for rank 3: **can any sequence of submissions, crashes or
restarts break an invariant without tripping FREEZE, or can an anonymous client
trip a global latch?** Crash-injection builds use the `hl_crashpoints` build
tag and are never shipped.

### 2.6 Known issues

The known limitations are listed in the
[bug bounty §3.2](BUG_BOUNTY.md#32-known-issues-not-eligible-as-reported).
Review notes on them are welcome, especially fix proposals.

## 3. Prior reviews (none independent)

| Review | Note |
|---|---|
| [Internal security review](SECURITY_AUDIT.md) (May 2026) | Self-assessment of web and API hardening; predates the current mining code |
| Internal audit checklist ([qsdm.tech/audit.html](https://qsdm.tech/audit.html)) | Self-maintained; a row passing is not an independent finding |
| Design critique rounds of the hardened mining path | Internal, model-assisted |
| Producer transition, edge relay and write-activation reviews | Internal |

## 4. Reproducible build

The network runs an untagged "hardened-legacy" build. The follower release
tooling rebuilds that exact `qsdm` bit for bit, so a reviewer can check that
the binary matches the source they read.

**Toolchain (pinned), release rc1109:**

- Go `1.26.11` (`GOTOOLCHAIN=go1.26.11`, fetched from the offline module
  proxy), inside
  `docker.io/library/golang@sha256:23ce71337b726608afb1bc00986e630a05034a87a87ea1fc2cd1ae5cf33387eb`
  (golang 1.26.10-bookworm, gcc 12.2.0), run by Podman with the network off.
- `GOFLAGS=-mod=readonly CGO_ENABLED=1`, `-trimpath`, `-buildvcs=false`,
  build tags `validator_only,dilithium_circl`. Two builds compared
  bit-identical.
- Each follower release records its own toolchain in its
  `follower-manifest.json`. The October review build used Go `1.26.9`
  (`GOTOOLCHAIN=local`) inside
  `docker.io/library/golang@sha256:bcef992b77b1e2031aaaa51da75cebc32da8e9c182e12e633ea79023c79d9eff`
  (golang 1.26.9-bookworm).
- Modules come from an offline module cache; `go.sum` still verifies every
  module. Without the cache, download modules with checksum verification
  (`GOSUMDB` on). If your build then does not reproduce the published
  checksums, report it: that is a review finding.

**Build twice and compare** (from the root of the review export):

```bash
HL1_MODPROXY='<module cache>' bash hl1/build.sh --out rev-1 --version <release>
HL1_MODPROXY='<module cache>' bash hl1/build.sh --out rev-2 --version <release>
bash hl1/build.sh --compare out/rev-1 out/rev-2      # must be bit-identical
```

Then compare `out/rev-1/SHA256SUMS` with the published release `SHA256SUMS`.

**Verify a published follower release bundle:**

```bash
python3 verify-follower-release.py <BUNDLE> \
    --public-key-json <release key JSON> --expected-key-id <KEY_ID> --qsdmcli <path to qsdmcli>
```

The last line must read `verify-follower-release: VERIFIED <release> qsdm <hash>`.
`--checksums-only` checks files but not the signature and prints
`SIGNATURE NOT VERIFIED`; such a bundle must not be treated as released.

**Run the tests** inside the pinned image:

```bash
HL1_WS='<path to tree>' hl1/linux.sh 'go test -tags validator_only,dilithium_circl ./...'
hl1/linux.sh 'go test -tags validator_only,dilithium_circl ./internal/legacymining/... ./pkg/chain/... ./pkg/poe/...'
HL1_WS='<path to tree>' hl1/linux.sh 'cd /work && python3 -B -m unittest discover -s hl1/tests'
hl1/linux.sh 'go test -tags validator_only,dilithium_circl ./cmd/hl-audit'
```

A small number of `pkg/api` tests are known to fail for environmental reasons;
the expected list ships with the tree (`hl1/BASELINE.md`).

**Run a local network for testing.** Start a `solo` or `network-producer` node
and one `network-follower` on your machine with the live activation heights
from [Consensus rules](CONSENSUS_RULES.md). Never point test traffic at
`api.qsdm.tech`.

## 5. Review checklist per component

Tick what you covered and say what you did not cover. A note that says "looked
at X and found nothing" is useful.

**C1 Consensus and block authentication**
- [ ] Does any path accept an unsigned or wrong-producer block at or above
      482,566, or an unsigned consensus message at or above 827,000?
- [ ] Does activation height 0 mean "always", and are paired settings enforced?
- [ ] Is every signature domain-separated and bound to the signer's address?
- [ ] Is the producer-transition prefix hash computed over exactly the history
      it claims?
- [ ] Can evidence or certificates from an untrusted source change state?

**C2 Mining admission and rewards**
- [ ] Can any submission, crash or restart sequence break I1–I7 without FREEZE?
- [ ] Can an anonymous client trip kill, freeze or admission-stopped?
- [ ] Is de-duplication durable before a reward is promised?
- [ ] Is the configuration parse strict, and is the config pinned to its hash?
- [ ] Is emission integer-only, and can the total ever exceed the schedule or
      the 90,000,000 CELL cap?

**C3 Mining protocol v2 and enrollment**
- [ ] Can an attestation be forged or replayed for another owner or GPU?
- [ ] Can enrollment skip the 10 CELL bond, reuse a reserved ID, or reuse an ID
      that already has receipts?
- [ ] Do the per-owner and global enrollment rate limits hold?
- [ ] Is the enrollment state root deterministic across nodes?

**C4 Wallets and signatures**
- [ ] Is ML-DSA-87 verification strict (lengths, encodings, context), with no
      malleability that changes a transaction ID?
- [ ] Is the address always SHA-256 of the exact public key that verified?
- [ ] Do nonces stop replay across restarts?
- [ ] Are keystore KDF parameters enforced on decrypt, and is AES-GCM nonce
      handling safe?
- [ ] Is the recovery-phrase derivation deterministic and free of bias?
- [ ] Can the account login challenge be replayed or bound to another wallet?
- [ ] Are Ed25519 transactions refused at admission?

**C5 Proof-of-Entanglement**
- [ ] Are 2–10 committed parents required from 816,600, and can a transfer name
      parents that are uncommitted, duplicated or its own?
- [ ] Is the cost of parent lookup bounded?

**C6 Edge relay settlement**
- [ ] Is the relay ID derived from the public key with its domain prefix?
- [ ] Are receipts limited (512), sorted, unique and bound by the receipt root?
- [ ] Can a settlement be replayed or credited to an unauthorized relay?
- [ ] Is the 70/15/15 split exact, and is the ecosystem wallet fixed?
- [ ] Do v1 pooled proofs fail closed?

**C7 Task actions**
- [ ] Are task actions signed from 625,000, and can reserved IDs be claimed?

**C8 Node and API**
- [ ] Does the producer's write allowlist fail closed?
- [ ] Are request sizes bounded on every write route?
- [ ] Do loopback-only services stay on loopback by default?
- [ ] Does a storage error stop the node instead of continuing?

**C9 Release build and provenance**
- [ ] Do two builds give identical `SHA256SUMS`, and do they match the
      published release?
- [ ] Does the follower verifier refuse every tampered file and a wrong key?
- [ ] Does `qsdm --snapshot-import` refuse a snapshot that does not match the
      pinned checkpoint or that the producer did not sign, and install
      nothing when it refuses? See
      [Verified snapshot bootstrap](SNAPSHOT_BOOTSTRAP.md).

**C10 P2P (optional)**
- [ ] What happens with many connections or large gossip messages on each
      topic, with and without the opt-in [P2P limits](P2P_LIMITS.md)?
- [ ] Can reputation bans be used to isolate an honest node?

## 6. How findings are tracked

1. **Vulnerabilities go private first.** Report through a private GitHub
   security advisory, or email as described in the
   [bug bounty](BUG_BOUNTY.md#1-how-to-report). Severity follows the
   [bug bounty rubric](BUG_BOUNTY.md#4-severity).
2. **Fixes are prepared in private** (a private advisory fork or branch). The
   reporter is invited to check the fix.
3. **Disclosure** follows the bounty timeline: a GitHub security advisory, a
   CVE where it applies, and an entry in the review log below.
4. **Review notes that contain no vulnerability** (coverage, hardening ideas,
   questions) can be public: open an issue titled `community-review: <component>`
   or a pull request that adds your note to the review log. If you are not sure
   whether something is exploitable, report it privately.
5. **Build attestations** (you rebuilt the release and the checksums matched, or
   did not) go in the review log with the commit, the release name and your
   `SHA256SUMS`.

## 7. Review log

Every review, build attestation, finding and program change is recorded here.
An empty log means nobody has reported a review yet; it does not mean the code
has been reviewed.

| ID | Date | Who | Component(s) | Commit / release | Type | Result | Link |
|---|---|---|---|---|---|---|---|
| R0 | 2026-10-17 | QSDM project | All | `8d7b159` (proposed) | Program | Community review and bug bounty published. Bounty tiers and a 50,000 CELL pool confirmed by the owner on 17 October 2026. Review export with build and follower-release tooling: **not yet published** | This page |
| R1 | 2026-11-12 | tokenist / swaplaner | 7 (task actions) | rc1109; fixed in rc1110, `fullnode-rc1110` and #198 (`8463dfb`) | Finding (Medium) | Any signed wallet could set any task's migration pointer (`migrated_to`). The producer refuses such a `migrate` since 2026-11-12 21:25 UTC, and it is a consensus rule from block 1,150,000. Reward 1,000 CELL, paid on 2026-11-13 in transfer `hive_wallet_1794563663796_436abb677e488a14` (block 1,094,886; shown with the reporter's consent) | [GHSA-ppp3-xm6g-w5wc](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-ppp3-xm6g-w5wc) |
| R2 | 2026-11-13 | tokenist / swaplaner | 7 (task actions), receipts | rc1110; fixed in rc1111, `fullnode-rc1111` and #209 (`6f4583c`) | Finding (Medium) | A signed task action could carry another transaction's ID and replace that transaction's receipt, so a successful transfer could read as failed. The producer refuses a taken ID since 2026-11-13 18:41 UTC, and it is a consensus rule from block 1,160,000; a scan of the whole chain found no reused ID. Reward 1,000 CELL, paid on 2026-11-15 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) in transfer `tx-e2cd4a631a1dce39833` (block 1,109,014; shown with the reporter's consent) | [GHSA-324j-w3cm-g7h4](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-324j-w3cm-g7h4) |
| R3 | 2026-11-13 | tokenist / swaplaner | C10 (P2P networking) | rc1112; fixed in rc1113, `fullnode-rc1113` and #223 | Finding (Low) | A genuine block that arrived before its parent was marked as seen before the append failed, so later copies were skipped and a P2P-only follower could stall until a restart. Blocks are now marked only after they are accepted, and early blocks wait in a bounded queue. No consensus change; supported full nodes (HTTPS sync) were not affected. Retested by the reporter on `fullnode-rc1113` on 2026-11-17. Reward 100 CELL, paid on 2026-11-15 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-4rpw-972x-mmjj](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-4rpw-972x-mmjj) |
| R4 | 2026-11-12 | leduckhuong | C6 (edge relay settlement) | `7ea6aa1` (public `main`); fixed in #211 (`d3f681c`) | Finding (Low) | The public source lacked the live network's relay-only rule, so a node built from it paid self-asserted proofs from the built-in edge task pools. The live network has enforced the rule since block 833,800 and was not affected. Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-hvhj-gj36-3g74](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-hvhj-gj36-3g74) |
| R5 | 2026-11-12 | leduckhuong | C8 (node and API) | `7ea6aa1` (public `main`); fixed in #211 (`d3f681c`), rc1113 and `fullnode-rc1113` | Finding (Low) | With the default configuration, any self-registered account could read `/api/admin/*`. The admin role is now required by default. The live network was not affected: the producer required the role, and the public API does not serve `/api/admin` or accept new accounts. Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-gjx8-hgvf-x868](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-gjx8-hgvf-x868) |
| R6 | 2026-11-12 | leduckhuong | C6 (edge relay settlement), C7 (task actions) | `7ea6aa1` (public `main`); fixed in rc1112, `fullnode-rc1112` and #218 (`a237f19`) | Finding (Medium) | A settled relay proof could be paid again as a plain submit on a custom task. Relay settlements are now valid only on the built-in resource tasks, a consumed proof or receipt stays consumed on every task, and a custom task pays nothing for an unverified submit. The producer applies these rules since 2026-11-15 12:23 UTC, and they are consensus rules from block 1,190,000; the live network has no custom task. Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-pvmr-f84x-2g52](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-pvmr-f84x-2g52) |
| R7 | 2026-11-12 | leduckhuong | C3 (mining protocol v2 and enrollment) | `7ea6aa1` (public `main`); fixed in rc1112, `fullnode-rc1112` and #218 (`a237f19`) | Finding (Low) | Enrollment compared GPU UUIDs exactly while the attestation verifier ignores case, so case variants of one UUID could hold several active enrollments. Enrollment now compares them without case: the producer since 2026-11-15 12:23 UTC, and a consensus rule from block 1,190,000. The live registry had no case-variant pair. Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-22vm-p5fh-3g3g](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-22vm-p5fh-3g3g) |
| R8 | 2026-11-18 | nouzenzou / Nouzenziel | C2 (mining rewards: PULSE settlement) | rc1115 (the live producer build); fixed in rc1116, `fullnode-rc1119`, #240 (`ef6b483`) and qsdm-mining-bootstrap #2 | Finding (Medium) | A PULSE settlement could give pool weight to addresses that are not members of the settling pool, and the hosted pool server accepted shares from addresses that had not joined. The chain now refuses such a settlement (the producer since 2026-11-18 13:51 UTC), and the pool server signs weights only for on-chain members (since 13:37 UTC), both before PULSE settlement activates at block 1,210,000. Reward paid from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-v66g-f9xw-qq74](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-v66g-f9xw-qq74) |
| R9 | 2026-11-18 | nouzenzou / Nouzenziel | C1 (block authentication), C10 (P2P networking) | `754be48` (public `main`); fixed in rc1117, `fullnode-rc1119` and #241 (`e33305f`) | Finding (Medium) | Below block 827,000, a follower that took blocks from P2P gossip trusted the block's `ProducerID` string, so a peer could hand a P2P-only follower a forged block or a forged genesis. Gossip now requires a valid producer signature at every height, and unsigned history comes only from the HTTPS sync, which pins the genesis hash. No consensus change; the producer and supported full nodes (HTTPS sync) were not affected. Reward paid from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-2gpf-cv9h-crqf](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-2gpf-cv9h-crqf) |
| R10 | 2026-11-18 | nouzenzou / Nouzenziel | C2 (mining admission), C3 (enrollment) | `754be48` (public `main`); fixed in #241 (`e33305f`) | Finding (Low) | The public source lacked the live producer's rule that admits signed enrollments in the I7 family audit, so a node built from it, producing blocks with the legacy-mining guard in canary mode, froze its mining admission on the first block with a free deferred-bond enrollment. The public source now has the rule. The live producer was not affected. Reward paid from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-88jv-w754-jx29](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-88jv-w754-jx29) |
| R11 | 2026-11-18 | nouzenzou / Nouzenziel | C8 (node and API) | `754be48` (public `main`); fixed in rc1117, `fullnode-rc1119` and #241 (`e33305f`) | Finding (Low) | API request signing checked the signature and the 300-second timestamp window but never the nonce, so a captured signed request could be replayed for five minutes. A verified nonce is now refused again (bounded store). Not reachable on the live network: the endpoints concerned are behind the operator login on a local-only listener. Reward paid from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-j76g-65j6-c4r5](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-j76g-65j6-c4r5) |
| R12 | 2026-11-17 | anonymous | C8 (node and API) | the live API and `654313b` (public `main`); fixed in rc1112, rc1117, `fullnode-rc1119` and #241 (`e33305f`) | Finding (Low) | The public audit checklist showed absolute server file paths in its text, and the task-action list showed its log path. The task-action list shows only a label since rc1112, and the audit endpoints replace server paths since rc1117 (2026-11-18 19:02 UTC). No key, token or other secret value was exposed. Reward paid from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-5697-xfr7-ww73](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-5697-xfr7-ww73) |
| R13 | 2026-11-17 | anonymous | C7 (task actions) | `654313b` (public `main`); fixed in rc1117, `fullnode-rc1119` and #241 (`e33305f`) | Finding (Low) | The task-action log's `NonceReplay` guard was never set, so the log refused only a repeated action ID. The chain already refused a repeated sender and nonce when it applied an action, so nothing reached a block. The log now refuses a replayed nonce with `409 nonce_replay` before the mempool. Reward paid from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-3jpc-2w9w-fvmx](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-3jpc-2w9w-fvmx) |
| R14 | 2026-11-16 | tokenist / swaplaner | C4 (wallets: `qsdmcli`, QSDM Hive) | `a85882d` (public `main`); fixed in #252 (`5565490`) and QSDM Hive 1.4.26 | Finding (Medium) | With `--force`, `qsdmcli wallet` reused an existing file, so recovery words written over a file that other local accounts could read stayed readable, and it followed a symbolic link at the target. It now writes a new owner-only file and renames it into place, and refuses links. QSDM Hive bundles qsdmcli and passes `--force` when you replace a file. A reward under the bug bounty | [GHSA-r8fq-7w48-2r8q](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-r8fq-7w48-2r8q) |
| R15 | 2026-11-14 | leduckhuong | C2 (mining admission), C7 (task actions) | public `main` before #223; fixed in #223 (`a85882d`) | Finding (Low) | The public source did not allow signed task actions in the I7 family audit, although the documentation lists them and its public route put them in the producer's mempool, so a producer built from it froze its mining guard on the first such action. The public source now allows the family, as the live producer build has since October 2026. The live network was not affected. Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-j55w-7973-p7p5](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-j55w-7973-p7p5) |
| R16 | 2026-11-14 | leduckhuong | C10 (P2P networking) | before rc1113; fixed in rc1113, `fullnode-rc1113` and #223 (`a85882d`) | Finding (Medium) | Gossip penalties for bad message content were charged to the neighbour that delivered the message, not to its signed author, so any peer could get an honest relay banned until the victim restarted. Content penalties now go to the signed author, and a transport ban ends after 24 hours. No consensus change. No live node could be reached this way: the producer had no P2P peers, and supported full nodes sync over HTTPS. Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-2qx4-hh58-mwc6](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-2qx4-hh58-mwc6) |
| R17 | 2026-11-14 | leduckhuong | C2 (mining rewards) | before rc1113; fixed in rc1113, `fullnode-rc1113` and #223 (`a85882d`) | Finding (Low) | On the documented boot path for a new producer, a later account restore replaced the reward funder with the follower's 1 CELL snapshot, and the first reward the funder could not cover froze mining. Rewards the funder cannot cover now stay owed while the producer keeps sealing blocks, and the node logs and counts the event. No consensus change; the live network was not affected. The funder account itself is a known issue ([bug bounty §3.2](BUG_BOUNTY.md#32-known-issues-not-eligible-as-reported)). Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-49pr-r7gw-fm56](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-49pr-r7gw-fm56) |
| R18 | 2026-11-14 | leduckhuong | C7 (task actions), C8 (node and API) | before rc1113; fixed in rc1112 and #212 (`60aebf1`) (the `limit`), and in rc1113, `fullnode-rc1113` and #223 (`a85882d`) | Finding (Medium) | Anonymous signed task actions, each with up to 100,000 characters of payload, could grow the task-action log without limit, and every submit read the whole log; a negative `limit` on the read route returned the whole log. A payload is now at most 4,096 bytes (HTTP 413 above that), duplicates are checked against an in-memory index, and a negative `limit` behaves like no `limit`. No consensus change; no CELL was at risk. Reward paid on 2026-11-18 from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards) | [GHSA-h5gg-343r-925w](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-h5gg-343r-925w) |
| R19 | 2026-11-26 | byfor8 | C9 (release build and provenance: the console miner's updater) | QSDM Console Miner `v0.4.7-rc.16` and earlier; fixed in `v0.4.7-rc.17` and #274 (`741c5c3`) | Finding (High) | The standalone console miner's legacy opt-in updater trusted the checksum from the update feed and applied staged binaries without an independent release signature, so a compromised feed or modified staged files could make it run an untrusted executable. The console miner now verifies a manifest signed by its own release key, and checks the target, the size and the SHA-256 before staging and again before installing | [GHSA-475r-g3f9-qrj5](https://github.com/qsdm-tech/QSDM/security/advisories/GHSA-475r-g3f9-qrj5) |
| R20 | 2026-11-20 | QSDM project | Bug bounty | — | Program | Monthly prizes, decided by the owner on 20 November 2026: each calendar month (UTC), the three hunters who received the most bounty CELL in that month get 1,000, 500 and 250 CELL, paid on days 1 to 10 of the next month from the [bug bounty wallet](BUG_BOUNTY.md#5-rewards). The prizes for November 2026 were paid on 2026-12-01 | [Bug bounty §5](BUG_BOUNTY.md#5-rewards), [bounty board](https://qsdm.tech/bounty.html) |
| R21 | 2026-12-03 | QSDM project | Bug bounty | — | Program | Ties, the bounty board and announcements. Hunters with equal bounty CELL in a month share the places they span, and, decided by the owner on 3 December 2026, split the prizes of those places equally (a tie for 1st–2nd: 750 CELL each; a tie for 3rd–4th: 125 CELL each). The bounty board's data is built from the chain every 2 minutes. A payout is posted to the QSDM Discord only with a known reason (a monthly prize, a recorded report, or a published advisory that credits the hunter); a hunter is named, and their advisory linked, only with their consent. The bug bounty wallet is also the network's Security fund from block 1,210,000 ([Genesis Policy v1.2](GENESIS_POLICY_v1.2.md)) | [Bug bounty §5](BUG_BOUNTY.md#5-rewards), [bounty board](https://qsdm.tech/bounty.html) |

Nineteen bounty reports are logged (R1 to R19); R0, R20 and R21 record program changes. No external reviews or build attestations have been logged yet.

**To add an entry**, include: a short ID (next free `R<n>`), the date, your
name or handle (or "anonymous"), the components from §2.2, the exact commit or
release you reviewed, the type (review notes, build attestation, finding,
program change), a one-line result, and a link to your notes or the advisory.
Vulnerability entries are added only after disclosure.

## 8. Relation to the audit checklist and mainnet gates

- The internal audit row `mining-01` ("mining protocol external audit") stays
  **pending**. This program does not close it by itself. The owner decides what
  evidence closes it; a suggested bar is: published review notes covering ranks
  1–4 from at least two reviewers independent of the project, at least two
  independent build attestations that match the release, and no open Critical
  or High findings.
- The mainnet gate in [Treasury policy §9](TREASURY_POLICY.md#9-mainnet-release-gates)
  now asks for a published security review of consensus, economics and custody
  with its findings fixed. The current path to it is this program.
- Public pages must keep saying that **no independent audit has been
  completed** until one has.

## 9. A professional audit remains welcome

If an audit firm, a foundation or a sponsor wants to carry out or fund an
independent audit, the project will share the full audit packet (system
overview, trust boundaries, threat model, ranked code map with entry points,
build and test instructions, known issues and expected deliverables) and give
the auditor the same build. Its findings would be logged here like any other
review, and the public pages would then say what was audited, by whom, and at
which commit.

## 10. Related pages

- [Bug bounty](BUG_BOUNTY.md)
- [Security model](SECURITY_MODEL.md)
- [Consensus rules in force](CONSENSUS_RULES.md)
- [Internal security review](SECURITY_AUDIT.md)
- [Network status](NETWORK_STATUS.md)
- [Security policy](https://github.com/qsdm-tech/QSDM/blob/main/SECURITY.md)
