#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
# shellcheck source=authorized-block-producers.sh
source "${SCRIPT_DIR}/authorized-block-producers.sh"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

assert_eq() {
  local want="$1"
  local got="$2"
  local label="$3"
  [[ "$want" == "$got" ]] || fail "$label (got: $got; want: $want)"
}

assert_eq 'true' "$(qsdm_normalize_bool TEST_BOOL YES)" 'boolean normalization accepts yes'
assert_eq 'false' "$(qsdm_normalize_bool TEST_BOOL '')" 'boolean normalization defaults false'
if qsdm_normalize_bool TEST_BOOL maybe >/dev/null 2>&1; then
  fail 'boolean normalization accepted an invalid value'
fi

input=' producer-one , producer-two,producer-one , producer-three '
assert_eq '3' "$(qsdm_authorized_block_producer_count "$input")" 'allowlist count de-duplicates values'
expected_toml=$'authorized_block_producers = [\n  "producer-one",\n  "producer-two",\n  "producer-three"\n]'
assert_eq "$expected_toml" "$(qsdm_render_authorized_block_producers_toml "$input")" 'allowlist TOML rendering'
assert_eq 'authorized_block_producers = []' "$(qsdm_render_authorized_block_producers_toml ' , , ' )" 'empty allowlist rendering'
if qsdm_render_authorized_block_producers_toml $'valid\ninvalid' >/dev/null 2>&1; then
  fail 'allowlist renderer accepted a newline-containing ID'
fi
if qsdm_render_authorized_block_producers_toml 'producer/with-slash' >/dev/null 2>&1; then
  fail 'allowlist renderer accepted an unsafe producer ID'
fi

for installer in "${SCRIPT_DIR}/../install-ubuntu-vps.sh" "${SCRIPT_DIR}/../bring-up-validator.sh"; do
  bash -n "$installer"
  grep -Fq 'authorized-block-producers.sh' "$installer" || fail "$(basename "$installer") does not source the shared parser"
  grep -Fq 'QSDM_AUTHORIZED_BLOCK_PRODUCERS' "$installer" || fail "$(basename "$installer") does not accept the allowlist setting"
  grep -Fq 'strict_secrets =' "$installer" || fail "$(basename "$installer") does not persist strict mode"
  grep -Fq 'authorized_block_producers' "$installer" || fail "$(basename "$installer") does not render the allowlist"
  grep -Fq 'QSDM_ALLOW_ANY_BLOCK_PRODUCER' "$installer" || fail "$(basename "$installer") does not handle the test-network opt-in"
done

# A refused start (exit 78: for example a follower with no pinned producer) must not restart in a loop.
grep -Fq 'RestartPreventExitStatus=78' "${SCRIPT_DIR}/../../config/qsdm.service" || fail 'config/qsdm.service restarts a refused start'
grep -Fq 'RestartPreventExitStatus=78' "${SCRIPT_DIR}/../bring-up-validator.sh" || fail 'bring-up-validator.sh restarts a refused start'

# bring-up-validator.sh refuses an empty producer pin before it changes anything (a dry run with no source tree
# stops before any build step), unless the test-network opt-in is given.
tmp="$(mktemp -d)"
bring_up() { TMPDIR="$tmp" bash "${SCRIPT_DIR}/../bring-up-validator.sh" --dry-run --skip-firewall --qsdm-home "$tmp/none" \
  --bootstrap /ip4/203.0.113.10/tcp/4001/p2p/test "$@" >"$tmp/out" 2>&1; }
if QSDM_AUTHORIZED_BLOCK_PRODUCERS='' QSDM_ALLOW_ANY_BLOCK_PRODUCER='' bring_up; then
  fail 'bring-up-validator.sh accepted a validator with no pinned producer'
fi
grep -Fq 'refuses to start without a pinned producer' "$tmp/out" || fail 'bring-up-validator.sh did not say why it refused'
QSDM_AUTHORIZED_BLOCK_PRODUCERS='' QSDM_ALLOW_ANY_BLOCK_PRODUCER='' bring_up --authorized-block-producer producer-one \
  || fail 'bring-up-validator.sh refused a pinned producer'
QSDM_AUTHORIZED_BLOCK_PRODUCERS='' QSDM_ALLOW_ANY_BLOCK_PRODUCER='' bring_up --allow-any-block-producer \
  || fail 'bring-up-validator.sh refused the test-network opt-in'
rm -rf "$tmp"

printf 'authorized block producer installer tests passed\n'
