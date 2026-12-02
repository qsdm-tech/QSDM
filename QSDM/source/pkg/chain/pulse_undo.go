package chain

// pulse_undo.go: putting back a failed PULSE transaction without copying whole stores.
//
// PulseStateStore.apply used to copy the whole PULSE store and the whole account store before every PULSE
// transaction, so that one failing half-way could be put back. A block of N joins then cost O(N x (members +
// accounts)), and a follower paid it twice per block (the speculative replay and the live apply), so free joins
// could grow the member set until a follower could no longer keep up. Instead:
//   - the PULSE store needs no copy: every op (join, leave, reclaim, settle) runs all of its checks before it changes
//     the store, so an op that fails leaves the store as it was;
//   - the accounts a transaction changes are known before it changes them (the sender it charges, then the escrow,
//     carry and payee accounts a reclaim or settle moves CELL between), so an accountUndo (account_undo.go) records only those, each
//     as it was before the transaction first touched it, and puts them back if the transaction fails.
// Errors, balances, nonces, the PULSE state and every state root are the same as with the whole-store copies;
// pulse_undo_test.go checks that against a copy of the old code on random transaction sequences.
