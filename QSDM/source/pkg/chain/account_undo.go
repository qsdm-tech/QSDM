package chain

// account_undo.go: putting back the accounts a failed transaction changed,
// without copying the whole account store. Each account is recorded as it was
// before the transaction first touched it; restore puts the recorded ones back
// and removes the ones that did not exist. TaskStateStore.applyEconomicTx uses
// it for the sender it charges (task_undo_test.go checks it against the
// whole-store copy it replaces).

// accountUndo is the undo record of one transaction. nil (no account store)
// does nothing.
type accountUndo struct {
	accounts *AccountStore
	prev     map[string]*Account // an address mapped to nil: the account did not exist
}

func newAccountUndo(accounts *AccountStore) *accountUndo {
	if accounts == nil {
		return nil
	}
	return &accountUndo{accounts: accounts, prev: map[string]*Account{}}
}

// touch records each address's account as it is now, unless this transaction
// already recorded it. Call it before the transaction changes the account.
func (u *accountUndo) touch(addrs ...string) {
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

// restore puts every recorded account back as it was, and removes the ones
// that did not exist.
func (u *accountUndo) restore() {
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
