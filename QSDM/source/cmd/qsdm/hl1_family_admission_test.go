package main

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/internal/v2wiring"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/governance/chainparams"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/mining/slashing"
)

// Whatever would freeze the rewards after a seal never enters the pool, and
// everything the audit accepts still does.
func TestHL1FamilyAdmission(t *testing.T) {
	prev := chain.QSDM20ActivationHeight()
	t.Cleanup(func() { chain.SetQSDM20ActivationHeight(prev) })
	chain.SetQSDM20ActivationHeight(1_400_000)
	who := strings.Repeat("e", 64)
	funder := chain.MiningRewardFunderAddress
	open := legacymining.TxFamilyPolicy{Enrollment: true}
	for _, c := range []struct {
		name   string
		tx     *mempool.Tx
		policy legacymining.TxFamilyPolicy
		tip    uint64
		ok     bool
	}{
		{"heartbeat", &mempool.Tx{ID: "h", Sender: funder, Recipient: funder}, open, 1_460_000, true},
		{"mining reward", &mempool.Tx{ID: "r", Sender: funder, Recipient: who, Amount: 1, ContractID: chain.MiningRewardContractID}, open, 1_460_000, true},
		{"a reward from someone else", &mempool.Tx{ID: "r2", Sender: who, Recipient: who, Amount: 1, ContractID: chain.MiningRewardContractID}, open, 1_460_000, false},
		{"wallet transfer", &mempool.Tx{ID: "w", Sender: who, ContractID: chain.WalletTransferContractID}, open, 1_460_000, true},
		{"task action", &mempool.Tx{ID: "t", Sender: who, ContractID: chain.TaskContractID}, open, 1_460_000, true},
		{"PULSE", &mempool.Tx{ID: "p", Sender: who, ContractID: chain.PulseContractID}, open, 1_460_000, true},
		{"token", &mempool.Tx{ID: "q", Sender: who, ContractID: chain.QSDM20ContractID}, open, 1_460_000, true},
		{"token for the first token block", &mempool.Tx{ID: "q1", Sender: who, ContractID: chain.QSDM20ContractID}, open, 1_399_999, true},
		{"token one block early", &mempool.Tx{ID: "q2", Sender: who, ContractID: chain.QSDM20ContractID}, open, 1_399_998, false},
		{"enrollment, open", &mempool.Tx{ID: "e", Sender: who, ContractID: enrollment.SignedContractID}, open, 1_460_000, true},
		{"enrollment, closed", &mempool.Tx{ID: "e1", Sender: who, ContractID: enrollment.SignedContractID}, legacymining.TxFamilyPolicy{}, 1_460_000, false},
		{"unsigned enrollment", &mempool.Tx{ID: "e2", Sender: who, ContractID: enrollment.ContractID}, open, 1_460_000, false},
		{"stream", &mempool.Tx{ID: "s", Sender: who, ContractID: chain.StreamContractID}, open, 1_460_000, false},
		{"recovery capsule", &mempool.Tx{ID: "c", Sender: who, ContractID: chain.RecoveryCapsuleContractID}, open, 1_460_000, false},
		{"slash", &mempool.Tx{ID: "x", Sender: who, ContractID: slashing.ContractID}, open, 1_460_000, false},
		{"governance", &mempool.Tx{ID: "g", Sender: who, ContractID: chainparams.ContractID}, open, 1_460_000, false},
		{"plain transfer without a contract", &mempool.Tx{ID: "n", Sender: who, Recipient: funder}, open, 1_460_000, false},
		{"nil", nil, open, 1_460_000, false},
	} {
		check := hl1FamilyAdmission(c.policy, func() uint64 { return c.tip })
		if err := check(c.tx); (err == nil) != c.ok || (err != nil && !errors.Is(err, errHL1TxFamily)) {
			t.Errorf("%s: %v, want accepted=%v", c.name, err, c.ok)
		}
	}
}

// The check stands in front of the layers that answer for their own family
// (the streams layer never calls the next one).
func TestHL1FamilyAdmissionIsInFrontOfTheStack(t *testing.T) {
	pool := mempool.New(mempool.DefaultConfig())
	seen := 0
	first := func(tx *mempool.Tx) error {
		seen++
		return hl1FamilyAdmission(legacymining.TxFamilyPolicy{Enrollment: true}, func() uint64 { return 1_460_000 })(tx)
	}
	v2wiring.ReinstallAdmissionGateBehind(pool, first, nil)
	for _, id := range []string{chain.StreamContractID, chain.RecoveryCapsuleContractID, slashing.ContractID, chainparams.ContractID} {
		if err := pool.Add(&mempool.Tx{ID: "tx-" + id, Sender: strings.Repeat("e", 64), ContractID: id}); !errors.Is(err, errHL1TxFamily) {
			t.Errorf("%s: %v, want the family refusal", id, err)
		}
	}
	// An accepted family still passes its own layer: a bad PULSE tx is refused there.
	if err := pool.Add(&mempool.Tx{ID: "bad-pulse", Sender: strings.Repeat("e", 64), ContractID: chain.PulseContractID}); err == nil || errors.Is(err, errHL1TxFamily) {
		t.Errorf("an unsigned PULSE tx: %v, want its own layer's refusal", err)
	}
	if seen != 5 {
		t.Errorf("the check saw %d transactions, want 5", seen)
	}
}

// main wires both checks; nothing else in the tree would notice if it did not.
func TestAdmissionChecksAreWired(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`adminProducer\.SetTaskAdmissionView\(v2Wired\.TaskState\)`,
		`if hl1Boot\.Canary\(\) \{\s+familyAdmit = hl1FamilyAdmission\(hl1Boot\.Families, adminProducer\.TipHeight\)`,
		`v2wiring\.ReinstallAdmissionGateBehind\(adminPool, familyAdmit, `,
	} {
		if !regexp.MustCompile(want).Match(src) {
			t.Errorf("main.go does not match %s", want)
		}
	}
}
