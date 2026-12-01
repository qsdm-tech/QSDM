package chain

import "sync/atomic"

// rc1120RulesHeight is the ONE activation height of the rc1120 consensus rules
// The issuance rule (issuance_rule.go) is the first of them; the
// other rc1120 rules use the same height. Zero means never: until a release
// sets it on every node (SetRC1120RulesHeight from the node's config), none of
// these rules apply and history replays exactly as before. Every node must use
// the same value, or nodes disagree at that height.
var rc1120RulesHeight atomic.Uint64

// SetRC1120RulesHeight sets the activation height (0 = never).
func SetRC1120RulesHeight(h uint64) { rc1120RulesHeight.Store(h) }

// RC1120RulesHeight returns the configured activation height (0 = never).
func RC1120RulesHeight() uint64 { return rc1120RulesHeight.Load() }

// RC1120RulesActiveAt reports whether the rc1120 rules bind at height h.
func RC1120RulesActiveAt(h uint64) bool {
	act := rc1120RulesHeight.Load()
	return act != 0 && h >= act
}
