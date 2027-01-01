package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// Two neighbouring accounts written as one, whose address holds the text of the
// first entry, give the same state root. The import must refuse that file.
func TestSnapshotImportRefusesAnAddressThatHoldsAnEntry(t *testing.T) {
	f := snapBuildChain(t, 8, true)
	snap := f.export(t)
	path := filepath.Join(snap, hl1AccountsName)
	var accounts []chain.Account
	if err := json.Unmarshal(hl1rRead(t, path), &accounts); err != nil {
		t.Fatal(err)
	}
	if len(accounts) < 2 {
		t.Fatalf("the fixture has %d account(s), the test needs 2", len(accounts))
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].Address < accounts[j].Address })
	merged := accounts[1]
	merged.Address = fmt.Sprintf("%s:%f:%d;%s", accounts[0].Address, accounts[0].Balance, accounts[0].Nonce, accounts[1].Address)
	data, err := json.Marshal(append([]chain.Account{merged}, accounts[2:]...))
	if err != nil {
		t.Fatal(err)
	}
	before, after := chain.NewAccountStore(), chain.NewAccountStore()
	if _, err := before.Load(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := after.Load(path); err != nil {
		t.Fatal(err)
	}
	if before.StateRoot() != after.StateRoot() {
		t.Fatal("the two files must have the same root for this test")
	}
	snapRehash(t, snap)
	stateDir := filepath.Join(t.TempDir(), "state")
	if _, err := snapImport(t, snap, stateDir, f.pinned(), nil); err == nil || !strings.Contains(err.Error(), "not a plain name") {
		t.Fatalf("import: %v, want a refusal of the address", err)
	}
	snapRequireUntouched(t, stateDir)
}

func TestSnapshotRequirePlainNames(t *testing.T) {
	dir := t.TempDir()
	acc, enr := filepath.Join(dir, "a.json"), filepath.Join(dir, "e.json")
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list := func(extra string) string {
		return `[{"address":"qsdm-system-funder","balance":1,"nonce":0},{"address":"` + extra + `","balance":1,"nonce":0}]`
	}
	escrow := chain.PulseEscrowAddress(strings.Repeat("a", 64), strings.Repeat("b", 64))
	for _, bad := range []string{"a:1.000000:0;b", "a:b", "a;b", escrow + ":c", escrow + ":1.000000:0;c", "qsdm-pulse-escrow-a:b"} {
		write(acc, list(bad))
		if err := snapshotRequirePlainNames(acc, enr); err == nil {
			t.Errorf("the address %q was accepted", bad)
		}
	}
	write(acc, list(escrow))
	if err := snapshotRequirePlainNames(acc, enr); err != nil {
		t.Fatalf("plain names and an escrow account, no enrollment file: %v", err)
	}
	write(enr, `{"records":[{"node_id":"rig-1"}]}`)
	if err := snapshotRequirePlainNames(acc, enr); err != nil {
		t.Fatalf("plain names: %v", err)
	}
	write(enr, `{"records":[{"node_id":"rig`+`\u0000`+`owner=x"}]}`)
	if err := snapshotRequirePlainNames(acc, enr); err == nil {
		t.Fatal("a NUL in the enrollment file was accepted")
	}
}
