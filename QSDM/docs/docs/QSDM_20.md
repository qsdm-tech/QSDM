# QSDM-20 tokens (version 1)

Status: active since block **1,400,000** (18 December 2026, 19:09 UTC). Anyone can create and send tokens. See
[Activation](#activation).

QSDM-20 lets anyone create a token on QSDM and send it to any QSDM address. Tokens live in the
chain's state next to CELL balances. Every token action is an ordinary QSDM transaction:

- signed with ML-DSA-87 by the sender's wallet key (the same key that holds the sender's CELL);
- ordered by the sender's account nonce, so it cannot be replayed;
- paying a fee in CELL of at least 100 dust (0.000001 CELL), which is burned: charged to the
  sender and credited to nobody ([Fee](#fee)).

There is no smart contract to audit for each token: the rules below are part of the protocol and
apply to every token the same way.

## Transactions

A QSDM-20 transaction has `contract_id` `qsdm/token/v1`. Its CELL `amount` is 0, its `recipient`
is empty and its gas limit is 0. The `payload` is a JSON object with an `action` field. The sender
must already have a CELL account: the transaction carries that account's current nonce, and the fee
(at least 100 dust, see [Fee](#fee)) is paid from it. Anyone can receive tokens, with or without a CELL account.

| Action | Fields | Who may send it | Effect |
| --- | --- | --- | --- |
| `create` | `symbol`, `name`, `decimals`, `max_supply`, `initial_supply`, `mint`, `mint_limit` | anyone | Creates a token. `initial_supply` goes to the sender, who becomes the token's issuer. |
| `transfer` | `token`, `to`, `amount` | a holder | Moves `amount` from the sender to `to`. |
| `mint` | `token`, `to`, `amount` | the issuer (`mint` = `issuer`) or anyone (`mint` = `open`) | Creates new units, never past `max_supply`. |
| `burn` | `token`, `amount` | a holder | Destroys `amount` of the sender's units. |
| `renounce` | `token` | the issuer | Turns minting off for good; `max_supply` becomes the amount minted so far. |

### Minting modes

- `none`: a fixed supply. `initial_supply` must equal `max_supply`.
- `issuer`: the issuer may mint to any address until `max_supply` units have been minted.
- `open` (fair launch): anyone, the issuer included, may mint up to `mint_limit` units per
  transaction, to themselves (`to` must be the sender), until `max_supply` units have been minted.
  `initial_supply` may be 0.

The protocol counts units minted and units burned separately. Burned units are gone: a mint is
allowed only while minted + amount <= `max_supply`, so burning never makes room for new units.

`renounce` sets the mint mode to `none`, sets `max_supply` to the amount minted so far and drops
`mint_limit`. It is refused when minting is already off (mint mode `none`).

### Field rules

- `symbol`: 1 to 12 characters, `A` to `Z` and `0` to `9`.
- `name`: 1 to 48 characters of `A` to `Z`, `a` to `z`, `0` to `9`, space, `.`, `-`, `&` and `'`, with at least one
  letter or digit.
- No two tokens share a symbol or a name: the network refuses a `create` whose symbol or name looks the same as an
  existing one. Capitals, spaces and punctuation do not count, and 0/O, 1/I/l, 5/S and 8/B count as the same. `CELL`
  and `QSDM` are reserved. A name can still be close to another, so identify a token by its id.
- `decimals`: an integer from 0 to 18. Amounts are always whole base units; wallets divide by
  10^decimals to show them.
- `max_supply`, `initial_supply`, `mint_limit`, `amount`: base units as a decimal string without
  leading zeros, from 1 to 2^256 - 1 (`initial_supply` may be `"0"` in `open` and `issuer` mode;
  `mint_limit` is present only in `open` mode). `initial_supply` is at most `max_supply`.
- `token`: a token id (below). `to`: a QSDM address (64 lowercase hex characters).
- Each action carries exactly the fields of its row in the table above; any other field is refused.

### Fee

From the activation height every token transaction pays a fee of at least **100 dust**
(0.000001 CELL), the same floor a relayed CELL transfer pays. A `fee_dust` below 100, `0` included,
is refused by the submit API and by mempool admission, and a block that carries such a transaction is
invalid. The fee is burned: it is taken from the sender's CELL account and credited to nobody. It is
charged only when the transaction applies; a refused transaction costs nothing.

The fee is part of the signed digest (below), so it cannot be raised after signing: wallets, SDK
callers and `qsdmcli` must sign with `fee_dust` set to 100 or more. `qsdmcli wallet sign-token-tx`,
the Go SDK and `qsdm-sdk` 0.5.1 and newer use 100 when no fee is given and refuse to sign a lower
one. `qsdm-sdk` 0.5.0 and older `qsdmcli` builds default to 0: pass the fee explicitly with them.

### Payload encoding

The payload is the compact JSON that Go's `encoding/json` writes for the action: keys in the order
`action`, `symbol`, `name`, `decimals`, `max_supply`, `initial_supply`, `mint`, `mint_limit`,
`token`, `to`, `amount`; absent fields left out; no spaces; and `<`, `>` and `&` inside strings
written as `encoding/json` escapes them (a backslash, `u` and four hex digits). A node refuses any
other spelling of the same action, so one action has exactly one payload. The submit API builds the
payload from the fields it receives, so a wallet never has to write it.

### Length-prefixed fields

The token id, the signature and the state root use one encoding of a list of fields. Each field
is written as `|`, its tag, `:`, the byte length of its value in decimal, `:` and the value:

```
T(tag, value) = "|" + tag + ":" + len(value) + ":" + value
```

Numbers are written in decimal without leading zeros. Because every value is preceded by its
length, no two different lists of fields give the same bytes.

### Token id

The id is the lowercase hex SHA-256 of the length-prefixed fields `qsdm/token/v1/id`, the creator's
address and the creating transaction's nonce:

```
T("domain", "qsdm/token/v1/id") T("creator", address) T("nonce", nonce)
```

It is known before the transaction is sent and is unique: one address can use each nonce once.

Example: the creator `abab...ab` (`ab` 32 times) and nonce 7 give

```
|domain:16:qsdm/token/v1/id|creator:64:abababababababababababababababababababababababababababababababab|nonce:1:7
id 78d65edcdf5af01c85401a31e3ffd6a4e19e90c16a62f3a222650ef8497b768a
```

### Signature

The transaction's ML-DSA-87 signature (FIPS 204, empty context) covers the 32-byte SHA-256 of a
length-prefixed encoding of: the domain `qsdm/token/v1/tx`, the sender, the nonce, the fee in dust,
the action and the action's fields in the order of the table above:

```
T("domain", "qsdm/token/v1/tx") T("sender", sender) T("nonce", nonce) T("fee_dust", fee) T("action", action)
```

followed by

| Action | Fields, in this order |
| --- | --- |
| `create` | `symbol`, `name`, `decimals`, `max_supply`, `initial_supply`, `mint`, `mint_limit` (empty when absent) |
| `transfer`, `mint` | `token`, `to`, `amount` |
| `burn` | `token`, `amount` |
| `renounce` | `token` |

Each field's tag is its JSON name. Every field is written as its tag, its byte length and its
bytes, so no two different transactions can encode the same; the action is covered too, so a
transfer and a mint with the same fields have different signatures. The public key in the
transaction must hash (SHA-256) to the sender's address. The public key and the signature are
written in lowercase hex.

The transaction's id is `qsdm20-` followed by the lowercase hex of the signed digest, so whoever
relays a transaction cannot change its id. The transaction's fee field, in CELL like on every QSDM
transaction, must be exactly the fee in dust divided by 10^8.

Example: sender `abab...ab`, nonce 7, a fee of 1500 dust, and a `transfer` of 1000 units of token
`cdcd...cd` to `efef...ef` (each 64 characters) give the digest
`a38b5c1cba8af0190de2c87489608e2a2977d227626ef91117a1a1797db5b648` of

```
|domain:16:qsdm/token/v1/tx|sender:64:abab...ab|nonce:1:7|fee_dust:4:1500|action:8:transfer|token:64:cdcd...cd|to:64:efef...ef|amount:4:1000
```

and the transaction id `qsdm20-a38b5c1cba8af0190de2c87489608e2a2977d227626ef91117a1a1797db5b648`.
The `create` of `GROOT`, name `Groot Coin`, 8 decimals, `max_supply` 1000000, `initial_supply`
250, mint `issuer`, by the same sender at nonce 0 with no fee, signs the digest
`d8edcbaca25b19b26a51c2c40fd51c0712d68b5ca5422289476334015870811d`. These examples test the
encoding only: a transaction sent to the network needs a fee of at least 100 dust.

### When a transaction is refused

A token transaction that breaks any rule (bad field, unknown token, not the issuer, not enough units,
over `max_supply` or `mint_limit`, a fee below 100 dust, below the activation height) is refused before it enters a block:
nothing is charged and the nonce does not move.

The submit API checks every rule against the current state before the mempool takes a transaction.
One that passes there but is made invalid by an earlier transaction in the same block (for example,
the units were spent first) is left out of that block, likewise with nothing charged. From the
activation height on, a follower refuses a block that carries an invalid token transaction (below it,
see [Activation](#activation)).

## State and the state root

The chain keeps, for each token: id, symbol, name, decimals, issuer, mint mode, `mint_limit`,
`max_supply`, minted, burned and the creation height; and for each holder their balance. Supply is
minted minus burned.

The token state has its own root: the SHA-256 of a canonical listing of every token and every non-zero
balance, sorted by token id and address:

```
T("domain", "qsdm/token/v1/state")
for each token, by id ascending:
  T("token", id) T("symbol", ...) T("name", ...) T("decimals", ...) T("issuer", ...) T("mint", ...)
  T("mint_limit", ... or empty) T("max_supply", ...) T("minted", ...) T("burned", ...) T("created_height", ...)
  for each holder of that token with a non-zero balance, by address ascending:
    T("holder", address) T("balance", units)
```

It joins the block's state root as a `qsdm-20` segment once the first token exists, the same way CELL
Streams and wallet recovery joined it:

```
root = hex(SHA-256("state:" + root + "\nqsdm-20:" + token root))
```

applied after the wallet recovery segment and before the enrollment segment. Blocks before the
first token keep exactly the roots they have today.

## Activation

QSDM-20 rules apply from block **1,400,000**. That height is compiled into release
`hardened-legacy-20261202-d7ffcd4-hl2-edge-go12611-ids-pqe-qsdm20`, so every node on that release agrees on it with no settings
change. A node reads `qsdm20_activation_height` from its configuration
(`[consensus] qsdm20_activation_height`, or the environment variable
`QSDM_QSDM20_ACTIVATION_HEIGHT`):

- unset or `0`: the release default, 1,400,000. `0` does not switch QSDM-20 off.
- any other number: that height. Every node must use the same value, so leave it unset or set it to
  `1400000`.
- an environment value that is not a decimal block height (for example `1,400,000` with commas): the
  node refuses to start.

Below the activation height nodes refuse token transactions at admission, so none enters a block; no
token rule runs, the token state stays empty and no state root changes. A `qsdm/token/v1` transaction
that reached a block below block 1,320,000 anyway (from a producer release older than QSDM-20) is a
plain CELL transfer of its `amount` to its `recipient`, paying its fee and using its nonce, and never
touches token state; from block 1,320,000 the rc1120 rules refuse a block that carries one below the
activation height ([Consensus rules](CONSENSUS_RULES.md#the-rc1120-rules-from-block-1320000)).

A node on an older release has no activation height and refuses the first block that carries a token
transaction, so it stops following the network there: full-node operators must run the release, or a
full-node release built from it, before block 1,400,000. `GET /api/v1/status` reports the height as
`consensus_auth.qsdm20_activation_height`, and `consensus_auth.qsdm20_active` says whether the next
block accepts token transactions.

## Public API

Reads (no key, any browser origin):

- `GET /api/v1/qsdm20/tokens`: all tokens, newest first (by creation height, then by id), with a
  cursor.
- `GET /api/v1/qsdm20/tokens/{id}`: one token, with its supply and its number of holders.
- `GET /api/v1/qsdm20/tokens/{id}/holders`: its holders, largest balance first (then by address),
  with a cursor.
- `GET /api/v1/qsdm20/balances/{address}`: every token an address holds, by token id, with a
  cursor.

The three lists return 200 items when the request names no `limit`. `?limit=` takes a positive
integer up to 1000; a larger value is clamped to 1000, and `0` or a value that is not a number is
refused (400). A page that has more after it ends with `next_cursor` and `has_more: true`; pass
`next_cursor` back as `?cursor=`. A cursor names the last item of the page (tokens:
`<created_height>:<token id>`; holders: `<balance>:<address>`; balances: the token id), so the pages
that follow do not shift when tokens are created.

Submit:

- `POST /api/v1/qsdm20/submit`: a signed QSDM-20 transaction, as the JSON object `sender`, `nonce`,
  `fee_dust`, `payload` (the action as a JSON object), `public_key` and `signature`. The node builds
  the transaction from these fields (payload, id and fee as above), checks it against its current
  state and puts it in the mempool. The response carries the transaction id (`tx_id`, for
  `GET /api/v1/receipts/{tx_id}`) and the token id (for a create, the id the new token gets). The
  sender's current nonce is the `nonce` of `GET /api/v1/mining/account?address={address}`.
  `fee_dust` must be at least 100. Until the activation height the node refuses every token
  transaction (422), with nothing charged.

A web page may submit from a browser only if its origin is listed in the producer's
`QSDM_QSDM20_SUBMIT_ALLOWED_ORIGINS`, a comma-separated list of exact origins (scheme, host and
port, for example `https://blackbeard.finance`). The match is exact, apart from letter case: no
wildcard, no subdomains and no `null` origin. The setting opens only `POST /api/v1/qsdm20/submit`
and its CORS preflight, with the `Content-Type` header and without credentials, so browser callers
should omit credentials; any other origin gets 403. Servers, `qsdmcli` and the SDKs send no
`Origin` header and are not affected. The sender's wallet signature authorizes the transaction.

Submit a transaction to the block producer's API. A producer with an activation height accepts signed
submissions once the next block can include tokens. A read-only follower serves the token and receipt
reads.

On the public network, `api.qsdm.tech`, `node.qsdm.tech` and `qsdm.tech` serve
`POST /api/v1/qsdm20/submit` from the producer, and its browser allowlist is `https://blackbeard.finance`
alone: a preflight from that origin gets `Access-Control-Allow-Origin: https://blackbeard.finance`, and
any other origin gets 403. Until block 1,400,000 the route refuses every token transaction (422, "not
active"), with nothing charged.

The full request and response shapes are in `openapi.yaml`.

## Wallets and tools

The simplest way is QSDM Hive 1.4.32 or newer on Windows or Linux with its browser extension 0.7.0 or newer: a website
you connected, such as blackbeard.finance, asks for the token transaction, Hive shows every detail, and after your
approval Hive signs and sends it. For website developers:
[the extension README](https://github.com/qsdm-tech/QSDM/tree/main/apps/qsdm-hive-wallet-extension#qsdm-20-tokens).

Three more tools build, sign and submit token transactions. Reads work against any node that serves
token state; the producer accepts submissions once the next block reaches the activation height and
refuses them before it. Sign with `fee_dust` of at least 100 ([Fee](#fee)):

- the Go SDK (`QSDM/source/sdk/go`): `SendQSDM20`, or `PrepareQSDM20`, `SignQSDM20` and
  `SubmitQSDM20` one at a time, with any ML-DSA-87 signer (`TransferSigner`), plus
  `GetQSDM20Tokens`, `GetQSDM20Token`, `GetQSDM20Holders` and `GetQSDM20Balances`;
- the JavaScript SDK (`qsdm-sdk` 0.5.1 and newer; `QSDM20_MIN_FEE_DUST` is 100): `sendQSDM20`,
  `prepareQSDM20`, `submitQSDM20` and the same four reads;
- `qsdmcli`: `wallet sign-token-tx` signs with a local keystore and prints the submit body,
  `qsdm20 submit` posts it, and `qsdm20 tokens`, `token`, `holders`, `balances` and `token-id` read.

Each of them defaults the fee to 100 dust (0.000001 CELL, burned) and refuses less. With `qsdmcli`:

```sh
qsdmcli wallet sign-token-tx --tx-file draft.json --auto-nonce --fee-dust 100 > signed.json
qsdmcli qsdm20 submit --file signed.json
```

`--fee-dust` overrides a `fee_dust` in the file; with neither, the fee is 100.

All three are checked against one set of test vectors,
`QSDM/source/sdk/go/testdata/qsdm20_vectors.json`: token ids, signing encodings, digests and
transaction ids, and payloads a node refuses. A node test computes every value in that file with
the node's own code and fails if the file differs, so a client that matches the vectors signs what
nodes verify. QSDM Hive for Windows (1.4.27 and newer) bundles `qsdmcli` for local token signing. Use
`wallet sign-token-tx` to sign a draft from a browser app, then import the signed JSON for review.

## Not in version 1

Allowances (`approve` and `transferFrom`), token logos or links, and contracts that hold tokens. Each
would be a new version of the contract id, so version 1 tokens keep working unchanged.
