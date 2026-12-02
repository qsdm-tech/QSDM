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
//     carry and payee accounts a reclaim or settle moves CELL between), so pulseAccountUndo records only those, each
//     as it was before the transaction first touched it, and puts them back if the transaction fails.
// Errors, balances, nonces, the PULSE state and every state root are the same as with the whole-store copies;
// pulse_undo_test.go checks that against a copy of the old code on random transaction sequences.

// pulseAccountUndo is the undo record of one PULSE transaction. nil (no account store: historical replay) does
// nothing.
type pulseAccountUndo struct {
	accounts *AccountStore
	prev     map[string]*Account // an address mapped to nil: the account did not exist
}

func newPulseAccountUndo(accounts *AccountStore) *pulseAccountUndo {
	if accounts == nil {
		return nil
	}
	return &pulseAccountUndo{accounts: accounts, prev: map[string]*Account{}}
}

// touch records each address's account as it is now, unless this transaction already recorded it. Call it before
// the transaction changes the account.
func (u *pulseAccountUndo) touch(addrs ...string) {
	if u == nil {
		return
	}
	u.accounts.mu.RLock()
	defer u.accounts.mu.RUnlock()
	for _, a := range addrs {
		if _, done := u.prev[a]; done {
			continue
		}
		if acc, ok := u.accounts.accounts[a]; ok {
			cp := *acc
			u.prev[a] = &cp
		} else {
			u.prev[a] = nil
		}
	}
}

// restore puts every recorded account back as it was, and removes the ones that did not exist.
func (u *pulseAccountUndo) restore() {
	if u == nil {
		return
	}
	u.accounts.mu.Lock()
	defer u.accounts.mu.Unlock()
	for a, acc := range u.prev {
		if acc == nil {
			delete(u.accounts.accounts, a)
			continue
		}
		cp := *acc
		u.accounts.accounts[a] = &cp
	}
}
