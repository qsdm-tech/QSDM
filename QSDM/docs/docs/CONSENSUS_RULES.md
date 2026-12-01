# Consensus rules

> **Status:** the rules in force on the public pilot network (pre-mainnet) as
> of 30 November 2026: the block producer runs release rc1120 since 2026-11-30 05:09 UTC.
> QSDM runs with a single block producer and no independent
> validators yet. The producer applies these rules when it builds a block, and
> every follower applies them again when it replays the block.

This page lists the block-validity rules in one place. Each rule switches on
at an activation height and stays on. `GET https://api.qsdm.tech/api/v1/status`
reports every rule in its `consensus_auth` block; if this page and the API
disagree, the API is right. The history of each upgrade is in
[Network upgrades](NETWORK_UPGRADES.md).

"MUST" and "MUST NOT" below describe what a node refuses. A block that breaks
a rule at or above its activation height is invalid; a follower refuses the
whole block. Blocks below an activation height keep replaying under the rules
they were produced with.

## Rules in force

| Rule | Activation height | Live since (UTC) | Status field in `/api/v1/status` | What is rejected |
|---|---|---|---|---|
| Signed task actions | 625,000 | Before October 2026 | `consensus_auth.task_action_signatures_active` | A task action without a valid ML-DSA signature |
| Transaction content root | 625,000 | Before October 2026 | `consensus_auth.tx_content_root_active` | A block whose transaction root does not commit the transactions' contents |
| Proof-of-Entanglement | 816,600 | 2026-10-11 13:18 | `consensus_auth.poe_activation_height`, `poe_active` | A transfer that does not name 2 to 10 valid committed parents |
| Signed consensus | 827,000 | 2026-10-12 18:11 | `consensus_auth.require_signed_votes`, `signed_message_activation_height`, `signed_consensus_active`, `unsigned_consensus_traffic_accepted` | Any BFT vote or consensus message without a valid ML-DSA signature |
| Relay-only paid edge tasks | 833,800 | 2026-10-13 13:21 | `consensus_auth.edge_relay_only_activation_height`, `edge_relay_only_active` | A paid edge task settlement that does not come through an authorized settlement relay |
| The rc1120 rules | 1,320,000 | Scheduled, about 2026-12-09 | `consensus_auth.rc1120_rules_activation_height`, `rc1120_rules_active`; until the height, `rc1120_shadow_refusals` counts the blocks the rules would have refused (it should stay `0`) | A transaction of a kind a block may not carry (a plain transfer other than the funder's heartbeat, for one), an unsigned task action, a negative or non-finite amount or fee, mining rewards above the schedule's block reward, a Relay settlement without a version 2 proof or with a payout its Relay did not sign, and a state root that does not commit the task and recovery-capsule replay guards ([details](#the-rc1120-rules-from-block-1320000)) |
| QSDM-20 tokens | 1,400,000 | Scheduled, about 2026-12-18 | `consensus_auth.qsdm20_activation_height`, `qsdm20_active` | A token transaction (contract `qsdm/token/v1`) that breaks the token rules: a bad field, payload or signature, a wrong nonce, an unknown token, a mint by an address that may not mint, more units than the sender holds, a mint past `max_supply` or `mint_limit`, or a fee below 100 dust ([details](#qsdm-20-tokens-from-block-1400000)) |
| The PULSE rule | 1,210,000 | Scheduled, about 2026-11-26 | none (the release default `pulse_activation_height`; every node on rc1114 uses 1,210,000) | PULSE pool transactions (join, leave, settle, reclaim) and member rewards to keyless escrow accounts ([details](#the-pulse-rule-from-block-1210000)) |
| Network-funded rewards | 1,210,000 | Scheduled, about 2026-11-26 | none (`tokenomics.block_reward_cell` shows 4.56 from the height; every node logs the fingerprint of the four values at boot) | A block whose rewards do not follow the 4.56 CELL schedule and the 85 / 8 / 5 / 2 split: a node without the rule computes a different state root ([details](#network-funded-rewards-from-block-1210000)) |
| The rc1113 rule | 1,230,000 | Scheduled, about 2026-11-29 | none (the release default `rc1113_rules_activation_height`; every node on rc1113 uses 1,230,000) | A `catalog-register` for a task ID that already holds stake or a pool ([details](#the-rc1113-rule-from-block-1230000)) |
| The rc1112 rules | 1,190,000 | Scheduled, about 2026-11-24 (the producer's admission applies them since 2026-11-15 12:23) | none (code constants: `RelaySettlementScopeActivationHeight`, `GPUUUIDFoldActivationHeight`, `CustomTaskPayActivationHeight`, `DeferredPruneActivationHeight`) | A Relay settlement on a task that is not a built-in resource task, one that reuses a consumed settlement proof or receipt, or one whose proof or receipt IDs are not 64 lowercase hex characters; a catalog action for a case variant of a reserved task ID; an enrollment of a GPU UUID that an active enrollment holds in another case; a submit that asks a task other than the built-in resource tasks for a reward. The block sweep also removes free enrollments that earned nothing in 60,480 blocks ([details](#the-rc1112-rules-from-block-1190000)) |
| Transaction ID uniqueness | 1,160,000 | Scheduled, about 2026-11-21 (the producer's API refuses a taken ID since 2026-11-13 18:41) | none (a code constant, `TxIDUniqueActivationHeight`) | A transaction whose ID is committed in the last 8,640 blocks or earlier in the same block, whatever its contract |
| Task migrate authorization | 1,150,000 | Scheduled, about 2026-11-19 (the producer's API enforces it since 2026-11-12 21:25) | none (a code constant, `TaskMigrateAuthActivationHeight`) | A task `migrate` not sent by the task's catalog manager, or to a target that is not another registered, unpaused task of the same manager, or that would make a cycle |

A node built from `QSDM/source` must use the same activation heights as the network it follows. The
relay-only rule is the one set in the node configuration: `[consensus] edge_relay_only_activation_height = 833800`
(or `QSDM_EDGE_RELAY_ONLY_ACTIVATION_HEIGHT=833800`) for the public pilot network; zero, the default, never
activates it. The reserved built-in task IDs have no activation height: every catalog action for them on the
public network was sent by the QSDM task manager wallet.

Live values on the public node:

```json
"consensus_auth": {
  "require_signed_votes": true,
  "signed_message_activation_height": 827000,
  "signed_consensus_active": true,
  "unsigned_consensus_traffic_accepted": false,
  "poe_activation_height": 816600,
  "poe_active": true,
  "edge_relay_only_activation_height": 833800,
  "edge_relay_only_active": true,
  "task_action_signatures_active": true,
  "tx_content_root_active": true
}
```

## The rules in detail

### Signed task actions (from block 625,000)

- A `qsdm/tasks/v1` task action in a block at or above height 625,000 MUST
  carry a valid ML-DSA signature from its sender, where
  `sender == hex(sha256(public_key))`.
- A signature that is present MUST verify at every height, also below the
  activation height.
- Since the node release of 15 October 2026, built-in system task IDs are
  reserved: only the project's owner key can register them.

Background: [Signed consensus rollout](SIGNED_CONSENSUS_ROLLOUT.md#task-action-signatures),
[Task registry](QSDM_TASK_REGISTRY.md).

### Transaction content root (from block 625,000)

- From height 625,000 a block's transaction root MUST commit the contents of
  its transactions, not only their IDs. Amount, recipient, payload and
  signature therefore cannot be changed without changing the block hash.
- Unlike the other rules, this one changes what a node computes. A node with a
  different activation height derives different block hashes and stops
  following the chain.

Background: [Signed consensus rollout](SIGNED_CONSENSUS_ROLLOUT.md#transaction-content-root-coordinated-fork).

### Proof-of-Entanglement (from block 816,600)

A signed wallet transfer (`qsdm/wallet-transfer/v1`) at height `h` MUST:

1. name 2 to 10 parents in `parent_cells`;
2. not repeat a parent, and not name its own ID as a parent;
3. use an ID that is not already used by a committed transaction in the
   reference window or earlier in the same block;
4. name only parents committed at heights `h-8640` to `h-1`, or earlier in the
   same block.

The public API started refusing transfers without valid parents (HTTP 422) at
block 816,240, shortly before the consensus rule applied at 816,600. Wallets
get parents from `GET /api/v1/chain/parents`. Details:
[Proof-of-Entanglement](PROOF_OF_ENTANGLEMENT.md).

### Signed consensus (from block 827,000)

- Every BFT vote and consensus message MUST carry a valid ML-DSA signature.
- Unsigned consensus traffic MUST be refused
  (`unsigned_consensus_traffic_accepted: false`).
- A signature that is present but invalid is refused at every height.

This rule stops forged consensus messages. It does not add validators: the
single producer signs every consensus message today. Details:
[Signed consensus rollout](SIGNED_CONSENSUS_ROLLOUT.md).

### Relay-only paid edge tasks (from block 833,800)

- A paid edge task (`qsdm-edge-worker` and its GPU and RAM variants) MUST
  settle only through an authorized settlement relay: a Relay whose
  key-derived ID is listed in the task's `authorized_relay_ids`, with a valid
  ML-DSA-87 Relay signature.
- Any other settlement of these tasks is rejected.

Paid resource work is in an operator-only test and is not yet open to other
miners. Details: [Edge pool](EDGE_POOL.md),
[Task registry](QSDM_TASK_REGISTRY.md).

### Task migrate authorization (from block 1,150,000)

- A `migrate` task action (payload `{"migrated_to":"<task id>"}`) MUST come
  from the task's catalog manager: the task is registered in the catalog and
  the sender equals its manifest's `manager`.
- The target MUST be another registered task of the same manager that is not
  paused, and following `migrated_to` from the target MUST NOT lead back to
  the task (a chain of more than 64 steps is refused too).
- A block that carries any other `migrate` is rejected. Blocks below
  1,150,000 replay as they were produced.

The producer's API (`/api/v1/tasks/actions/submit-signed`) has refused such
a migrate with 403 since node release rc1110 (2026-11-12 21:25 UTC), and
the producer never puts a refused action in a block, so full nodes on older
releases keep following until they upgrade. Code:
`QSDM/source/pkg/chain/task_migrate_auth.go`. Details:
[Task registry](QSDM_TASK_REGISTRY.md),
[Network upgrades](NETWORK_UPGRADES.md).

### Transaction ID uniqueness (from block 1,160,000)

- A transaction ID names one transaction, whatever its contract. From block
  1,160,000 a block MUST NOT carry a transaction whose ID is committed in the
  Proof-of-Entanglement reference window (the last 8,640 blocks) or earlier in
  the same block. Wallet transfers follow this rule since block 816,600; it
  now covers every contract: task actions, enrollments, mining and system
  transactions.
- A block that breaks it is rejected. Blocks below 1,160,000 replay as they
  were produced.
- Receipts are final: once an ID has a committed receipt, no later
  transaction changes it.

The producer's API (`/api/v1/tasks/actions/submit-signed`) has refused a
signed task action whose ID another transaction holds since node release
rc1111 (2026-11-13 18:41 UTC): 409, `status` `duplicate`, `mempool_status`
`id_taken`. The producer leaves such a transaction out of its blocks, so full
nodes on older releases keep following until they upgrade. Code:
`QSDM/source/pkg/chain/txid_unique.go`. Details:
[Network upgrades](NETWORK_UPGRADES.md).

### QSDM-20 tokens (from block 1,400,000)

Native tokens (contract `qsdm/token/v1`); their rules are in [QSDM-20 tokens](QSDM_20.md). Release
`hardened-legacy-20261202-d7ffcd4-hl2-edge-go12611-ids-pqe-qsdm20` compiles in the height 1,400,000: a node
uses it when `[consensus] qsdm20_activation_height` (env `QSDM_QSDM20_ACTIVATION_HEIGHT`) is unset
or `0`, so `0` cannot switch the rules off, and a node whose environment value is not a decimal
height refuses to start. From the height:

- a block MUST NOT carry a token transaction that the token rules refuse (field rules, the canonical
  payload, the ML-DSA-87 signature by the key that hashes to the sender, the nonce, the token, who may
  mint, the sender's units, `max_supply` and `mint_limit`);
- a token transaction MUST pay a fee of at least 100 dust (0.000001 CELL), the floor of a relayed
  CELL transfer. The fee is burned: charged to the sender and credited to nobody;
- the token state joins the state root as a `qsdm-20` segment once the first token exists.

Below the height no token rule runs and no state root changes; from block 1,320,000 the rc1120 rules
refuse a block that carries a token transaction below the QSDM-20 height. A node on a release without
the height refuses the first block that carries a token transaction, so full-node operators must
upgrade before block 1,400,000. `GET /api/v1/status` reports `consensus_auth.qsdm20_activation_height`
(`1400000`) and `qsdm20_active` (whether the next block accepts token transactions).

### The rc1120 rules (from block 1,320,000)

From block 1,320,000 (about 9 December 2026) every node checks each block
against the rules below: when it makes a block, when it appends one and when
it replays one. A block that breaks one of them is invalid. Blocks below
1,320,000 replay as they were produced.

- **Transaction kinds.** A block MUST carry only these transactions: the
  reward funder's heartbeat (no contract, from `qsdm-system-funder` to
  itself, amount and fee 0), mining rewards sent by the funder
  (`qsdm/mining-reward/v1`), wallet transfers (`qsdm/wallet-transfer/v1`),
  task actions (`qsdm/tasks/v1`), PULSE transactions (`qsdm/pulse/v1`),
  signed enrollments (`qsdm/enroll/v2`), CELL stream actions
  (`qsdm/streams/v1`) and wallet recovery capsules
  (`qsdm/wallet-recovery/v1`). Each kind keeps its own checks, and every
  kind but the funder's two is signed by its sender. Any other transaction
  makes the block invalid: a transfer with no contract other than the
  heartbeat, a mining reward from anyone but the funder, an unsigned v1
  enrollment (`qsdm/enroll/v1`), the slashing and governance contracts, any
  other contract, and an empty transaction entry.
- **Signed task actions.** A task action MUST carry its ML-DSA signature and
  public key, whatever `task_action_signature_activation_height` the node
  is configured with.
- **Amounts.** Every transaction's amount and fee MUST be finite and not
  negative, and a task action's fee MUST be 0.
- **Shape.** A task action MUST name no recipient and have gas limit 0; a
  signed enrollment MUST name no recipient and have amount 0; every
  transaction MUST have gas limit 0.
- **Issuance.** The funder MAY send only its heartbeat and mining rewards;
  a mining reward has fee 0, a positive finite amount and a recipient other
  than the funder. The mining rewards in one block MUST add up, in block
  order, to at most the block reward the emission schedule sets for its
  height (4.56 CELL from block 1,210,000), within a relative allowance of
  2^-40 for a reward split over several miners. A reward counts in full,
  whatever part of it goes to the network funds, a PULSE escrow account or
  a deferred bond.
- **Replay guards in the state root.** The block state root also commits
  the task replay guards (the task action IDs already used and each
  sender's last task nonce) and the action IDs used by wallet recovery
  capsules, folded in as a running hash that starts from the state after
  block 1,319,999. A node whose guards differ computes a different state
  root from that block on.
- **Relay settlement v2.** A pooled Relay settlement MUST carry a version 2
  proof (`qsdm-edge-settlement/v2`); a version 1 proof is refused. The
  Relay's ML-DSA-87 signature covers the task, round and slot the proof
  settles and the amounts it pays (the reward and its 70 / 15 / 15 shares,
  in dust), and the chain pays exactly those amounts. The proof's receipt
  root commits each receipt's ID, digest, work units and memory; when the
  proof carries its receipts, every node recomputes the root, the receipt
  count and the unit and memory totals from them. The earlier caps stay.
  What remains trusted is the authorized Relay's claim that its receipts are
  real, verified work ([Edge pool](EDGE_POOL.md)).

From that height the producer leaves out of its blocks every transaction
these rules refuse. The height is built into node release rc1120
(`[consensus] rc1120_rules_activation_height`, or
`QSDM_RC1120_RULES_ACTIVATION_HEIGHT`, override it; every node must use the
same value, so leave both unset). At start the node logs
`rc1120 rules: activation height set` with `from_height` 1320000.

Release rc1120 also brings these changes, which need no height:

- **Shadow counting.** Until block 1,320,000 a node on rc1120 checks each
  block it makes or appends as if the rules applied, and counts the blocks
  they would refuse in `consensus_auth.rc1120_shadow_refusals` (it should
  stay `0`); `rc1120_shadow_checked` counts the blocks checked since the
  node started. Nothing is refused.
- **The block maker must be known.** A node that appends blocks made by
  other nodes (every node that does not produce blocks itself) refuses to
  start, with exit code 78, when it has neither a block-maker schedule
  (`[consensus.producer_transition]`, see
  [Producer transition](PRODUCER_TRANSITION.md)) nor a pinned producer
  (`[consensus] authorized_block_producers`). A node that pins producers
  accepts only blocks they signed. `QSDM_ALLOW_ANY_BLOCK_PRODUCER=true`
  lifts the refusal on an isolated test network only. Full nodes:
  [Run a full node](RUN_A_FULL_NODE.md).
- **Signed transaction gossip.** A transaction that nodes gossip as a
  signed transaction is signed over a new digest: version 2, every field
  length-prefixed, under the domain `qsdm/signed-tx/v2`. A version 1
  signature is refused. No wallet signs this format; wallets sign their own
  transfer and action formats, which do not change.
- **Gossip penalties.** A peer is penalized only for a gossiped transaction
  that is invalid in itself, not for one that this node refuses because of
  its own state (a nonce already used, for example).

### The PULSE rule (from block 1,210,000)

From block 1,210,000 blocks MAY carry `qsdm/pulse/v1` transactions: `join`
and `leave` (a member), `settle` (an authorized pool's ML-DSA-87 signed
settlement batch) and `reclaim` (a member, after 8,640 blocks). A mining
reward for a pool member is paid to that member's keyless escrow account
`qsdm-pulse-escrow-<pool>:<member>`, which only a `settle` or a `reclaim`
empties. A `settle` MUST name an authorized pool and its key, a higher
sequence than the pool's last, and only escrowed, unsettled proofs; its fee
is at most 300 basis points and each payee at most 2,000 CELL per
8,640-block epoch (the rest carries forward). A settlement, a pooled proof
and a sequence number are accepted once. Below 1,210,000 every such
transaction is refused. The PULSE state folds into the block state root
once it holds anything (after the QSDM-20 segment).

The height and the authorized pool are release defaults of node release
rc1114 (`[consensus] pulse_*` and `QSDM_PULSE_*` override them; every node
must use the same values, so leave them unset). Code:
`QSDM/source/internal/pulse/`, `QSDM/source/pkg/chain/pulse_*.go`. How the
pool works: [PULSE](PULSE.md).

### Network-funded rewards (from block 1,210,000)

From block 1,210,000 the block reward is 4.56 CELL (456,000,000 dust). It halves when the current
epoch's allocation has been issued, and the block that completes an allocation pays exactly the
remainder, so each epoch issues exactly its allocation and the 90,000,000 CELL cap holds. Every mining
reward paid from that height is split in dust: 8 % to the Operations fund, 5 % to the Play Rewards fund
and 2 % to the Security fund, each rounded down, and the rest to the miner (for a PULSE pool member, into
the member's escrow account). While the Security fund holds 100,000 CELL or more, its share goes to the
miner. A deferred bond fills from the miner's part only, and the producer's per-owner epoch cap counts the
miner's 85 % only. Blocks below 1,210,000 replay as before. From block 1,320,000 every node also refuses a
block whose mining rewards add up to more than the block reward, the network funds' shares included
([the rc1120 rules](#the-rc1120-rules-from-block-1320000)).

The height and the three fund addresses are built into node release rc1119 and later
(`[consensus] network_rewards_activation_height`, `network_rewards_ops_fund`, `network_rewards_play_fund`,
`network_rewards_security_fund`, or `QSDM_NETWORK_REWARDS_*`, override them). Every node must use the same
four values, so leave them unset: a node refuses to start when only some of the four are set, and it logs the
fingerprint of the four values at boot (`Network rewards scheduled`, `03d0cefa44060f7e` for the published
values). Policy: [Genesis Policy v1.2](GENESIS_POLICY_v1.2.md) clause 9. Schedule:
[CELL tokenomics](CELL_TOKENOMICS.md) §3.

### The rc1113 rule (from block 1,230,000)

From block 1,230,000 a block MUST NOT carry a task `catalog-register` for a
task ID that already holds stake or a funded pool: a catalog entry can be
registered only for a task ID nobody has put CELL into yet. Every other
catalog action and every task action are unchanged.

Blocks below 1,230,000 replay as they were produced. The height is the
release default of node release rc1113 (`[consensus]
rc1113_rules_activation_height`, or `QSDM_RC1113_RULES_ACTIVATION_HEIGHT`,
override it; every node must use the same value, so leave both unset). Code:
`QSDM/source/pkg/chain/rc1113_rules.go`, `task_state.go`. Details:
[Network upgrades](NETWORK_UPGRADES.md).

### The rc1112 rules (from block 1,190,000)

From block 1,190,000 a block MUST NOT carry:

- a Relay settlement (a submit whose payload declares the Relay settlement
  source) on a task that is not one of the three built-in resource tasks
  (`qsdm-edge-worker`, `qsdm-edge-worker-gpu`, `qsdm-edge-worker-ram`), or a
  submit on such a task whose proof names a settlement proof ID or receipt ID
  that a settlement already consumed;
- a Relay settlement whose proof ID or receipt IDs are not 64 lowercase
  hexadecimal characters;
- a task catalog action for a task ID that differs from a reserved built-in
  task ID only in letter case or surrounding whitespace, whoever sends it;
- an enrollment whose `gpu_uuid` an active enrollment holds in any letter
  case;
- a submit that asks a task other than the built-in resource tasks for a
  reward (`reward_amount` above 0): such a task pays nothing for an unverified
  submit until a verified design exists. A submit with reward 0, `fund`,
  `stake`, `withdraw` and the catalog actions are unchanged, and reward booked
  before the height stays claimable.

In the sweep after each block's transactions, every node also removes each
active free ("use mining earnings") enrollment whose bond fill is still zero
60,480 blocks (7 days at 10-second blocks) after the height it was enrolled
at. Its node ID and GPU are free again, and the miner can enroll again for
free. A record that earned anything, an upfront-bonded record and a revoked
record are kept. The removal changes the enrollment state, so a node that
does not apply it stops at block 1,190,000.

Blocks below 1,190,000 replay as they were produced. The producer's admission
has applied the transaction rules since node release rc1112 (2026-11-15 12:23
UTC) and leaves such transactions out of its blocks. Code:
`QSDM/source/pkg/chain/relay_settlement_scope.go`, `task_id_canonical.go`,
`custom_task_pay.go`, `QSDM/source/pkg/mining/enrollment/gpu_uuid_fold.go`,
`deferred_prune.go`. Details: [Network upgrades](NETWORK_UPGRADES.md).

## Other checks on every transfer

These have no activation height; they apply to every signed transfer:

- the ML-DSA-87 signature MUST verify under the sender's public key, and the
  sender address MUST equal `hex(sha256(public_key))`;
- the nonce MUST be the sender's next nonce (no replays, no gaps);
- the balance MUST cover amount plus fee.

See [Signed transfers](V040_WALLET_SEND_DESIGN.md) and
[Replay protection](V041_REPLAY_PROTECTION_DESIGN.md). Mining admission rules
(protocol v2 only, NVIDIA attestation, signed enrollment, 10 CELL bond) are in
[Mining protocol v2](MINING_PROTOCOL_V2.md).

## Not yet

- **Ed25519 stream session keys.** Ed25519 transactions are refused since
  16 October 2026 (`ed25519_tx_accepted: false`). That is an admission rule,
  not a block rule: a block does not record a transaction's signature
  algorithm. CELL stream session keys are still Ed25519. The block rule that
  retires them is in the code but has no height yet: in a block at or above
  `[consensus] stream_ed25519_retirement_height` (env
  `QSDM_STREAM_ED25519_RETIREMENT_HEIGHT`), a stream open, which registers an
  Ed25519 session key, MUST be refused; streams opened below it can still take
  receipts, settle and close. Today `stream_ed25519_retirement_height` is `0`
  and `stream_ed25519_session_keys_retired` is `false`. Metrics:
  `qsdm_tx_gossip_ed25519_rejected_total` (Ed25519 transactions refused) and
  `qsdm_stream_ed25519_retirement_height`.
- **QSDM-20 tokens.** Scheduled, not yet in force: from block 1,400,000
  ([details](#qsdm-20-tokens-from-block-1400000)). Until then nodes refuse
  token transactions and the token state stays empty.
- **Decentralised block production.** There is one block producer at a time,
  run by the project, and no independent validators. Since 19 October 2026 the
  plan is for miners to produce blocks, in stages, instead of a set of
  independent validators; it is designed, not built, and it is the next step.
  On 13 November 2026 block production moved to the project's full node in
  Japan, the standby block maker, for a live turn (blocks 1,095,602 to
  1,095,784) and back to the producer with a new key; there is still one
  block producer at a time.
- **Independent external audit.** None has been completed. The
  [security review](SECURITY_AUDIT.md) is a self-assessment. Review now runs as
  an open [community review with a bug bounty](COMMUNITY_REVIEW.md), which is
  not an audit; a professional audit remains welcome.

See the [Roadmap](ROADMAP.md) and [Security model](SECURITY_MODEL.md).
