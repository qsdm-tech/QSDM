package chain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/crypto"
	"github.com/blackbeardONE/QSDM/pkg/governance/chainparams"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/mining/slashing"
)

// The rc1120 transaction rules R0/R3/R4 (tx_rules.go). The planned height is
// used for the pure rule; any non-zero height behaves the same.
const txRulesH = 1_320_000

func setRC1120ForTest(t *testing.T, h uint64) {
	t.Helper()
	SetRC1120RulesHeight(h)
	t.Cleanup(func() { SetRC1120RulesHeight(0) })
}

// Family shapes as the first-party builders make them. The signatures are
// placeholders: the rules check families and shapes, and each family's applier
// verifies its own signature on replay.
const trSig, trPub = "5167", "7075"

func trWalletTransfer() *mempool.Tx {
	return &mempool.Tx{ID: "wt-1", Sender: strings.Repeat("a", 64), Recipient: strings.Repeat("b", 64), Amount: 3,
		Fee: 0.25, ContractID: WalletTransferContractID, Payload: []byte(`{}`), Signature: trSig, PublicKey: trPub}
}

func trTask() *mempool.Tx { // qsdmTaskActionMempoolTx: no recipient, fee 0, gas 0
	return &mempool.Tx{ID: "ta-1", Sender: strings.Repeat("c", 64), Amount: 5, Nonce: 3,
		ContractID: TaskContractID, Payload: []byte(`{}`), Signature: trSig, PublicKey: trPub}
}

func trPulse() *mempool.Tx {
	return &mempool.Tx{ID: "pu-1", Sender: strings.Repeat("d", 64), Fee: 0.001, Nonce: 4,
		ContractID: PulseContractID, Payload: []byte(`{}`), Signature: trSig, PublicKey: trPub}
}

func trEnroll() *mempool.Tx { // SignedEnvelope.ToTransaction: no recipient, amount 0
	return &mempool.Tx{ID: "en-1", Sender: strings.Repeat("e", 64), Fee: 0.001, Nonce: 5,
		ContractID: enrollment.SignedContractID, Payload: []byte(`{}`), Signature: trSig, PublicKey: trPub}
}

func trStream() *mempool.Tx {
	return &mempool.Tx{ID: "st-1", Sender: strings.Repeat("f", 64), Nonce: 6, ContractID: StreamContractID, Payload: []byte(`{}`)}
}

func trRecovery() *mempool.Tx {
	return &mempool.Tx{ID: "rc-1", Sender: strings.Repeat("0", 64), Nonce: 7, ContractID: RecoveryCapsuleContractID, Payload: []byte(`{}`)}
}

func trWith(tx *mempool.Tx, f func(*mempool.Tx)) *mempool.Tx {
	f(tx)
	return tx
}

type txRuleCase struct {
	name string
	rule string // the rule (or candidate clause) that must refuse it
	tx   *mempool.Tx
}

// refusedTxShapes is every shape the rules refuse, each refused by exactly one
// rule, so removing any rule or clause fails a case.
func refusedTxShapes() []txRuleCase {
	negZero := math.Copysign(0, -1)
	return []txRuleCase{
		// R0: the families a block may carry.
		{"plain transfer between users", RC1120RuleFamily, &mempool.Tx{ID: "p1", Sender: "alice", Recipient: "bob", Amount: 1}},
		{"plain transfer of nothing", RC1120RuleFamily, &mempool.Tx{ID: "p2", Sender: "alice", Recipient: "bob"}},
		{"plain transfer out of the funder", RC1120RuleFamily, &mempool.Tx{ID: "p3", Sender: MiningRewardFunderAddress, Recipient: "outsider", Amount: 1}},
		{"heartbeat with an amount", RC1120RuleFamily, trWith(funderHeartbeat(0), func(tx *mempool.Tx) { tx.Amount = 5 })},
		{"heartbeat with a fee", RC1120RuleFamily, trWith(funderHeartbeat(0), func(tx *mempool.Tx) { tx.Fee = 0.1 })},
		{"heartbeat with amount -0", RC1120RuleFamily, trWith(funderHeartbeat(0), func(tx *mempool.Tx) { tx.Amount = negZero })},
		{"heartbeat shape from another sender", RC1120RuleFamily, &mempool.Tx{ID: "p4", Sender: "alice", Recipient: MiningRewardFunderAddress}},
		{"mining reward not from the funder", RC1120RuleFamily, &mempool.Tx{ID: "r1", Sender: "alice", Recipient: "bob", Amount: 1, ContractID: MiningRewardContractID}},
		{"token contract while QSDM-20 is off", RC1120RuleFamily, &mempool.Tx{ID: "u1", Sender: "alice", Recipient: "bob", Amount: 1, ContractID: "qsdm/token/v1"}},
		{"another unknown contract", RC1120RuleFamily, &mempool.Tx{ID: "u2", Sender: "alice", ContractID: "qsdm/bridge/v1", Payload: []byte(`{}`)}},
		{"unsigned v1 enrollment", RC1120RuleFamily, &mempool.Tx{ID: "e1", Sender: "alice", Fee: 0.001, ContractID: enrollment.ContractID, Payload: []byte(`{}`)}},
		{"slashing", RC1120RuleFamily, &mempool.Tx{ID: "s1", Sender: "alice", Fee: 1, ContractID: slashing.ContractID, Payload: []byte(`{}`)}},
		{"governance", RC1120RuleFamily, &mempool.Tx{ID: "g1", Sender: "alice", Fee: 1, ContractID: chainparams.ContractID, Payload: []byte(`{}`)}},
		{"null transaction", RC1120RuleFamily, nil},
		// R4: amounts and fees.
		{"negative amount", RC1120RuleShape, trWith(trWalletTransfer(), func(tx *mempool.Tx) { tx.Amount = -1 })},
		{"negative fee", RC1120RuleShape, trWith(trWalletTransfer(), func(tx *mempool.Tx) { tx.Fee = -0.5 })},
		{"NaN amount", RC1120RuleShape, trWith(trWalletTransfer(), func(tx *mempool.Tx) { tx.Amount = math.NaN() })},
		{"NaN fee", RC1120RuleShape, trWith(trPulse(), func(tx *mempool.Tx) { tx.Fee = math.NaN() })},
		{"+Inf amount", RC1120RuleShape, trWith(trWalletTransfer(), func(tx *mempool.Tx) { tx.Amount = math.Inf(1) })},
		{"-Inf fee", RC1120RuleShape, trWith(trWalletTransfer(), func(tx *mempool.Tx) { tx.Fee = math.Inf(-1) })},
		{"signed enrollment with a negative fee", RC1120RuleShape, trWith(trEnroll(), func(tx *mempool.Tx) { tx.Fee = -0.5 })},
		{"task action with a negative amount", RC1120RuleShape, trWith(trTask(), func(tx *mempool.Tx) { tx.Amount = -1 })},
		{"task action with a fee", RC1120RuleShape, trWith(trTask(), func(tx *mempool.Tx) { tx.Fee = 0.5 })},
		{"task action with fee -0", RC1120RuleShape, trWith(trTask(), func(tx *mempool.Tx) { tx.Fee = negZero })},
		// R3: task actions are signed.
		{"unsigned task action", RC1120RuleTaskSignature, trWith(trTask(), func(tx *mempool.Tx) { tx.Signature, tx.PublicKey = "", "" })},
		{"task action without its public key", RC1120RuleTaskSignature, trWith(trTask(), func(tx *mempool.Tx) { tx.PublicKey = "" })},
		{"task action without its signature", RC1120RuleTaskSignature, trWith(trTask(), func(tx *mempool.Tx) { tx.Signature = "" })},
		// The R4 candidate clauses, one case each.
		{"task action with a recipient", "candidate_task_recipient", trWith(trTask(), func(tx *mempool.Tx) { tx.Recipient = "someone" })},
		{"task action with a gas limit", "candidate_task_gas", trWith(trTask(), func(tx *mempool.Tx) { tx.GasLimit = 1 })},
		{"signed enrollment with a recipient", "candidate_enroll_recipient", trWith(trEnroll(), func(tx *mempool.Tx) { tx.Recipient = "someone" })},
		{"signed enrollment with an amount", "candidate_enroll_amount", trWith(trEnroll(), func(tx *mempool.Tx) { tx.Amount = 1 })},
		{"wallet transfer with a gas limit", "candidate_gas", trWith(trWalletTransfer(), func(tx *mempool.Tx) { tx.GasLimit = 21000 })},
	}
}

func txRuleOf(err error) string {
	var re *TxRuleError
	if errors.As(err, &re) {
		return re.Rule
	}
	return ""
}

// Every refused shape is refused at the height and above it, by its rule, on
// the follower's block check and the producer's scope alike; one block below
// the height, and with the height 0 (never), it is not.
func TestTxRules_RefusedShapes(t *testing.T) {
	for _, c := range refusedTxShapes() {
		t.Run(c.name, func(t *testing.T) {
			setRC1120ForTest(t, txRulesH)
			for _, h := range []uint64{txRulesH, txRulesH + 1, 1 << 62} {
				err := CheckBlockTxRules(blockOf(h, c.tx))
				if !errors.Is(err, ErrTxRule) || txRuleOf(err) != c.rule {
					t.Fatalf("block at %d: got %v (rule %q), want rule %q", h, err, txRuleOf(err), c.rule)
				}
				if err := newTxRuleScope(h).check(c.tx); txRuleOf(err) != c.rule {
					t.Fatalf("producer scope at %d: got %v, want rule %q", h, err, c.rule)
				}
			}
			if err := CheckBlockTxRules(blockOf(txRulesH-1, c.tx)); err != nil {
				t.Fatalf("one block below the height: %v", err)
			}
			if err := newTxRuleScope(txRulesH - 1).check(c.tx); err != nil {
				t.Fatalf("producer scope one block below the height: %v", err)
			}
			SetRC1120RulesHeight(0)
			if err := CheckBlockTxRules(blockOf(txRulesH, c.tx)); err != nil {
				t.Fatalf("height 0 (never): %v", err)
			}
			if err := newTxRuleScope(txRulesH).check(c.tx); err != nil {
				t.Fatalf("producer scope with height 0: %v", err)
			}
		})
	}
}

// A refusal names the block, the transaction's index and its ID.
func TestTxRules_RefusalNamesTheTransaction(t *testing.T) {
	setRC1120ForTest(t, 10)
	err := CheckBlockTxRules(blockOf(12, funderHeartbeat(0), &mempool.Tx{ID: "alice-to-outsider", Sender: "alice", Recipient: "outsider", Amount: 100}))
	if err == nil || !strings.Contains(err.Error(), "block 12 tx 1") || !strings.Contains(err.Error(), `"alice-to-outsider"`) ||
		!strings.Contains(err.Error(), RC1120RuleFamily) {
		t.Fatalf("got %v", err)
	}
}

// Every family a block may carry passes at the height, alone and together.
func TestTxRules_AllowedFamilies(t *testing.T) {
	setRC1120ForTest(t, txRulesH)
	allowed := map[string]*mempool.Tx{
		"funder heartbeat":   funderHeartbeat(0),
		"funder reward":      funderReward(1, "miner", scheduleCell),
		"wallet transfer":    trWalletTransfer(),
		"signed task action": trTask(),
		"signed task start":  trWith(trTask(), func(tx *mempool.Tx) { tx.ID, tx.Amount = "ta-2", 0 }),
		"PULSE":              trPulse(),
		"signed enrollment":  trEnroll(),
		"free enrollment":    trWith(trEnroll(), func(tx *mempool.Tx) { tx.ID, tx.Fee = "en-2", 0 }),
		"CELL stream":        trStream(),
		"recovery capsule":   trRecovery(),
	}
	var all []*mempool.Tx
	for name, tx := range allowed {
		if err := CheckBlockTxRules(blockOf(txRulesH, tx)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if err := newTxRuleScope(txRulesH).check(tx); err != nil {
			t.Errorf("%s (producer scope): %v", name, err)
		}
		all = append(all, tx)
	}
	if err := CheckBlockTxRules(blockOf(txRulesH, all...)); err != nil {
		t.Fatalf("a block of every family: %v", err)
	}
}

// With the height 0 (the default) nothing is refused anywhere: blocks, the
// producer scope, the applier and the task signature check behave as before.
func TestTxRules_HeightZeroChangesNothing(t *testing.T) {
	SetRC1120RulesHeight(0)
	for _, c := range refusedTxShapes() {
		for _, h := range []uint64{0, 1, txRulesH, 1 << 62} {
			if err := CheckBlockTxRules(blockOf(h, c.tx)); err != nil {
				t.Fatalf("%s at %d: %v", c.name, h, err)
			}
			if err := newTxRuleScope(h).check(c.tx); err != nil {
				t.Fatalf("%s at %d (producer scope): %v", c.name, h, err)
			}
		}
	}
	accounts := NewAccountStore()
	accounts.Credit("alice", 10)
	a := NewEnrollmentAwareApplier(accounts, nil)
	a.SetHeightFn(func() uint64 { return 1 << 62 })
	if err := a.ApplyTx(&mempool.Tx{ID: "p", Sender: "alice", Recipient: "bob", Amount: 1}); err != nil {
		t.Fatalf("applier: %v", err)
	}
	prev := TaskActionSignatureActivationHeight()
	t.Cleanup(func() { SetTaskActionSignatureActivationHeight(prev) })
	SetTaskActionSignatureActivationHeight(0)
	if err := VerifyTaskActionSignature(TaskAction{ID: "x", Sender: "s", TaskID: "t", Action: "start", Timestamp: "ts"}, "", "", 1<<62); err != nil {
		t.Fatalf("task signature: %v", err)
	}
}

// The candidate clauses are separate from R0-R4: R0-R4 alone accept every
// candidate case, each clause refuses its own case, and emptying the clause
// list (what the history scan may do to any one clause) leaves every R0-R4
// refusal in place.
func TestTxRules_CandidateClausesAreSeparate(t *testing.T) {
	want := []string{"candidate_task_recipient", "candidate_task_gas", "candidate_enroll_recipient",
		"candidate_enroll_amount", "candidate_gas"}
	if got := TxRuleCandidateClauses(); !reflect.DeepEqual(got, want) {
		t.Fatalf("clauses %v, want %v", got, want)
	}
	covered := map[string]int{}
	for _, c := range refusedTxShapes() {
		if !strings.HasPrefix(c.rule, "candidate_") {
			continue
		}
		covered[c.rule]++
		if err := checkTxRules(c.tx, txRulesH); err != nil {
			t.Errorf("%s: R0-R4 refuse a candidate case: %v", c.name, err)
		}
		if err := checkTxRuleCandidates(c.tx); txRuleOf(err) != c.rule {
			t.Errorf("%s: got %v, want clause %q", c.name, err, c.rule)
		}
	}
	for _, name := range want {
		if covered[name] != 1 {
			t.Errorf("clause %s has %d test cases, want 1", name, covered[name])
		}
	}

	setRC1120ForTest(t, txRulesH)
	saved := txRuleCandidates
	t.Cleanup(func() { txRuleCandidates = saved })
	txRuleCandidates = nil
	for _, c := range refusedTxShapes() {
		err := CheckBlockTxRules(blockOf(txRulesH, c.tx))
		if strings.HasPrefix(c.rule, "candidate_") {
			if err != nil {
				t.Errorf("%s with no candidate clauses: %v", c.name, err)
			}
		} else if txRuleOf(err) != c.rule {
			t.Errorf("%s with no candidate clauses: got %v, want rule %q", c.name, err, c.rule)
		}
	}
}

// The applier's own gate (defence in depth): from the height a plain transfer
// or an unrouted contract is refused inside EnrollmentAwareApplier.ApplyTx; the
// funder heartbeat still applies; below the height and with the height 0 the
// fallthrough is unchanged. Without a height function the applier leaves it to
// the block checks, which use the block's own height.
func TestTxRules_ApplierRefusesUnsignedTransfersFromTheHeight(t *testing.T) {
	setRC1120ForTest(t, 100)
	applier := func(h uint64, withHeight bool) *EnrollmentAwareApplier {
		accounts := NewAccountStore()
		accounts.Credit("alice", 10)
		accounts.Credit(MiningRewardFunderAddress, 10)
		a := NewEnrollmentAwareApplier(accounts, nil)
		if withHeight {
			a.SetHeightFn(func() uint64 { return h })
		}
		return a
	}
	plain := func() *mempool.Tx { return &mempool.Tx{ID: "p", Sender: "alice", Recipient: "bob", Amount: 1} }
	unrouted := func() *mempool.Tx {
		return &mempool.Tx{ID: "u", Sender: "alice", Recipient: "bob", Amount: 1, ContractID: "qsdm/token/v1"}
	}

	if err := applier(99, true).ApplyTx(plain()); err != nil {
		t.Fatalf("below the height a plain transfer applies: %v", err)
	}
	if err := applier(99, true).ApplyTx(unrouted()); err != nil {
		t.Fatalf("below the height an unrouted contract applies: %v", err)
	}
	a := applier(100, true)
	if err := a.ApplyTx(plain()); txRuleOf(err) != RC1120RuleFamily {
		t.Fatalf("plain transfer at the height: %v", err)
	}
	if err := a.ApplyTx(unrouted()); txRuleOf(err) != RC1120RuleFamily {
		t.Fatalf("unrouted contract at the height: %v", err)
	}
	if acc, _ := a.Accounts().Get("alice"); acc.Balance != 10 || acc.Nonce != 0 {
		t.Fatalf("refused transfers changed alice: %+v", acc)
	}
	if err := a.ApplyTx(funderHeartbeat(0)); err != nil {
		t.Fatalf("the funder heartbeat at the height: %v", err)
	}
	if err := applier(0, false).ApplyTx(plain()); err != nil {
		t.Fatalf("no height function: %v", err)
	}
	SetRC1120RulesHeight(0)
	if err := applier(1<<40, true).ApplyTx(plain()); err != nil {
		t.Fatalf("height 0 (never): %v", err)
	}
}

// R3 inside the applier: on a node configured without a task-action signature
// height, an unsigned task action replays below the rc1120 height and is
// refused from it. A genuine signature still verifies.
func TestTxRules_TaskActionsMustBeSignedFromTheHeight(t *testing.T) {
	prev := TaskActionSignatureActivationHeight()
	t.Cleanup(func() { SetTaskActionSignatureActivationHeight(prev) })
	SetTaskActionSignatureActivationHeight(0)
	setRC1120ForTest(t, 100)

	a := TaskAction{ID: "x", Sender: "s", TaskID: "t", Action: "start", Timestamp: "ts"}
	if err := VerifyTaskActionSignature(a, "", "", 99); err != nil {
		t.Fatalf("below the height: %v", err)
	}
	for _, sp := range [][2]string{{"", ""}, {"5167", ""}, {"", "7075"}} {
		if err := VerifyTaskActionSignature(a, sp[0], sp[1], 100); !errors.Is(err, ErrTaskActionUnsigned) {
			t.Fatalf("sig %q pub %q at the height: %v", sp[0], sp[1], err)
		}
	}
	unsigned := taskTx(t, TaskAction{ID: "u-1", Sender: hex.EncodeToString([]byte("legacy-sender")),
		TaskID: "t", Action: "start", Timestamp: "ts"}, "", "")
	if err := taskApplier(t, 99).ApplyTx(unsigned); errors.Is(err, ErrTaskActionUnsigned) {
		t.Fatalf("applier below the height: %v", err)
	}
	if err := taskApplier(t, 100).ApplyTx(unsigned); !errors.Is(err, ErrTaskActionUnsigned) {
		t.Fatalf("applier at the height: %v", err)
	}
	genuine, sig, pub := signedTaskAction(t)
	if err := VerifyTaskActionSignature(genuine, sig, pub, 100); err != nil {
		t.Fatalf("a genuine signature at the height: %v", err)
	}
	SetRC1120RulesHeight(0)
	if err := VerifyTaskActionSignature(a, "", "", 1<<40); err != nil {
		t.Fatalf("height 0 (never): %v", err)
	}
}

// History: with the rules active from height 1, every sampled live block above
// the early d7 driver era passes (heartbeats and mining rewards, from the
// reward contract era to 1,166,611). The early rewards the d7 driver sent as
// plain transfers (heights
// 7..106,697) and the genesis seed are plain transfers R0 refuses, which is why
// the rules need an activation height.
func TestTxRules_LiveHistorySamples(t *testing.T) {
	setRC1120ForTest(t, 1)
	samples := loadLiveSamples(t)
	var passed, legacy, heartbeats int
	for _, s := range samples {
		blk := &Block{Height: s.Height, Transactions: s.Transactions}
		var sum float64
		for _, tx := range s.Transactions {
			sum += tx.Amount
		}
		err := CheckBlockTxRules(blk)
		switch {
		case s.Height == 0:
			moved := &Block{Height: 1, Transactions: s.Transactions}
			if err != nil || txRuleOf(CheckBlockTxRules(moved)) != RC1120RuleFamily {
				t.Errorf("genesis: at 0 %v; the seed at height 1 must be refused by R0", err)
			}
		case s.Height <= 106_697 && sum > 0:
			if txRuleOf(err) != RC1120RuleFamily || !strings.HasPrefix(s.Transactions[0].ID, "solo-reward-") {
				t.Errorf("height %d: legacy shape: %v", s.Height, err)
			}
			legacy++
		default:
			if err != nil {
				t.Errorf("height %d (producer %s): %v", s.Height, s.ProducerID, err)
			}
			if sum == 0 {
				heartbeats++
			}
			passed++
		}
	}
	t.Logf("%d samples: %d pass (%d heartbeat-only), %d early plain-transfer rewards refused", len(samples), passed, heartbeats, legacy)
	if passed < 300 || heartbeats == 0 || legacy == 0 {
		t.Fatalf("the samples lost a class: %d pass, %d heartbeat-only, %d legacy", passed, heartbeats, legacy)
	}
}

// taskSigner signs task actions with a fresh ML-DSA-87 key, as a wallet does.
type taskSigner struct {
	d      *crypto.Dilithium
	sender string
	pub    string
}

func newTaskSigner(t *testing.T) *taskSigner {
	t.Helper()
	d := crypto.NewDilithium()
	if d == nil {
		t.Skip("ML-DSA signer unavailable in this build")
	}
	t.Cleanup(d.Free)
	pub := d.GetPublicKey()
	sum := sha256.Sum256(pub)
	return &taskSigner{d: d, sender: hex.EncodeToString(sum[:]), pub: hex.EncodeToString(pub)}
}

func (s *taskSigner) tx(t *testing.T, a TaskAction) *mempool.Tx {
	t.Helper()
	a.Sender = s.sender
	canonical, err := CanonicalTaskActionSigningBytes(a)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := s.d.Sign(canonical)
	if err != nil {
		t.Fatal(err)
	}
	return taskTx(t, a, hex.EncodeToString(sig), s.pub)
}

// newTxRulesNode is an issuanceNode whose applier also routes task actions.
func newTxRulesNode(t *testing.T) *issuanceNode {
	t.Helper()
	n := newIssuanceNode(t)
	n.bp.applier.(*EnrollmentAwareApplier).SetTaskStateStore(NewTaskStateStore())
	return n
}

func stakeAction(id string) TaskAction {
	return TaskAction{ID: id, TaskID: "task-1", Action: "stake", Amount: 5, Timestamp: "2026-11-23T00:00:00Z"}
}

// End to end: a producer without the rules seals a block that moves alice's
// balance with an unsigned plain transfer, and one that charges a signed task
// action a fee its sender never signed. A follower that pins that producer (so
// the blocks are authorized) appends both while the rules are off. From the
// rc1120 height it refuses each one before the replay copy, and its tip and
// balances do not move.
func TestTxRules_FollowerRefusesUnsignedTransfer(t *testing.T) {
	signer := newTaskSigner(t)
	feeTask := func() *mempool.Tx {
		tx := signer.tx(t, stakeAction("stake-with-fee"))
		tx.Fee = 4
		return tx
	}
	for _, tc := range []struct {
		name, rule string
		tx         func() *mempool.Tx
		holder     string
		before     float64
		after      float64
	}{
		{"an unsigned plain transfer of alice's 100", RC1120RuleFamily, func() *mempool.Tx {
			return &mempool.Tx{ID: "alice-to-outsider", Sender: "alice", Recipient: "outsider", Amount: 100}
		}, "alice", 100, 0},
		{"a task fee nobody signed", RC1120RuleShape, feeTask, signer.sender, 10, 1},
	} {
		build := func() []*Block {
			SetRC1120RulesHeight(0) // a producer with the rules removed
			p := newTxRulesNode(t)
			p.accounts.Credit(signer.sender, 10)
			key, _ := newBFTKey(t)
			p.bp.SetBlockSigner(key)
			return []*Block{p.produce(t, funderHeartbeat(0)), p.produce(t, tc.tx())}
		}
		for _, withRules := range []bool{false, true} {
			blocks := build()
			f := newTxRulesNode(t)
			f.accounts.Credit(signer.sender, 10)
			f.bp.SetAuthorizedBlockProducers([]string{blocks[0].ProducerID})
			if withRules {
				setRC1120ForTest(t, 1)
			}
			if err := f.bp.TryAppendExternalBlock(blocks[0]); err != nil {
				t.Fatalf("%s: genesis: %v", tc.name, err)
			}
			err := f.bp.TryAppendExternalBlock(blocks[1])
			got := balanceOf(f.accounts, tc.holder)
			if !withRules {
				if err != nil || got != tc.after || f.bp.TipHeight() != 1 {
					t.Fatalf("%s without the rules: err %v, holder %v, tip %d", tc.name, err, got, f.bp.TipHeight())
				}
				continue
			}
			if !errors.Is(err, ErrTxRule) || txRuleOf(err) != tc.rule {
				t.Fatalf("%s with the rules: got %v, want rule %q", tc.name, err, tc.rule)
			}
			if strings.Contains(err.Error(), "replay") {
				t.Fatalf("%s: refused during the replay, not by the block check before it: %v", tc.name, err)
			}
			if got != tc.before || f.bp.TipHeight() != 0 || balanceOf(f.accounts, "outsider") != 0 {
				t.Fatalf("%s: the refused block changed state: holder %v, tip %d", tc.name, got, f.bp.TipHeight())
			}
			SetRC1120RulesHeight(0)
		}
	}
}

// Every family the producer seals today replays on a follower with the rules
// active: the heartbeat, a mining reward, a signed wallet transfer and a signed
// task action.
func TestTxRules_FollowerAcceptsTheLiveFamilies(t *testing.T) {
	setRC1120ForTest(t, 1)
	signer := newTaskSigner(t)
	env, transfer := signedWalletTransfer(t)
	p := newTxRulesNode(t)
	f := newTxRulesNode(t)
	for _, n := range []*issuanceNode{p, f} {
		n.accounts.Credit(signer.sender, 10)
		n.accounts.Credit(env.Sender, 10)
	}
	blocks := []*Block{
		p.produce(t, funderHeartbeat(0)),
		p.produce(t, funderReward(1, "miner", scheduleCell), transfer, signer.tx(t, stakeAction("stake-1"))),
	}
	if len(blocks[1].Transactions) != 3 {
		t.Fatalf("the producer dropped %d of 3 transactions", 3-len(blocks[1].Transactions))
	}
	for _, b := range blocks {
		if err := f.bp.TryAppendExternalBlock(b); err != nil {
			t.Fatalf("height %d: %v", b.Height, err)
		}
	}
	if balanceOf(f.accounts, "miner") != scheduleCell || balanceOf(f.accounts, env.Recipient) != env.Amount ||
		balanceOf(f.accounts, signer.sender) != 5 {
		t.Fatalf("balances: miner %v, recipient %v, task sender %v", balanceOf(f.accounts, "miner"),
			balanceOf(f.accounts, env.Recipient), balanceOf(f.accounts, signer.sender))
	}
}

// The producer drops what the rules refuse with a TxFailed receipt (the plain
// transfer, and the task fee that only the scope catches: the task applier
// would charge it) and seals the rest, so its block passes the follower check.
func TestTxRules_ProducerDropsRefusedTx(t *testing.T) {
	setRC1120ForTest(t, 1)
	signer := newTaskSigner(t)
	p := newTxRulesNode(t)
	p.accounts.Credit(signer.sender, 10)
	rs := NewReceiptStore()
	p.bp.SetAppendReceiptStore(rs)
	p.produce(t, funderHeartbeat(0))

	feeTask := signer.tx(t, stakeAction("stake-with-fee"))
	feeTask.Fee = 4
	// A heartbeat of its own ID: the receipt of block 0's "heartbeat" owns that one.
	beat := trWith(funderHeartbeat(1), func(tx *mempool.Tx) { tx.ID = "heartbeat-1" })
	blk := p.produce(t, &mempool.Tx{ID: "alice-pays", Sender: "alice", Recipient: "bob", Amount: 1}, feeTask, beat)
	if len(blk.Transactions) != 1 || blk.Transactions[0].ID != "heartbeat-1" {
		t.Fatalf("block 1 holds %d txs", len(blk.Transactions))
	}
	if balanceOf(p.accounts, "alice") != 100 || balanceOf(p.accounts, signer.sender) != 10 {
		t.Fatalf("a dropped tx was applied: alice %v, task sender %v", balanceOf(p.accounts, "alice"), balanceOf(p.accounts, signer.sender))
	}
	for id, rule := range map[string]string{"alice-pays": RC1120RuleFamily, "stake-with-fee": RC1120RuleShape} {
		r, ok := rs.Get(id)
		if !ok || r.Status != ReceiptFailed || !strings.Contains(r.Error, ErrTxRule.Error()) || !strings.Contains(r.Error, rule) {
			t.Fatalf("receipt of %s: %+v (want TxFailed by %s)", id, r, rule)
		}
	}
	if err := CheckBlockTxRules(blk); err != nil {
		t.Fatal(err)
	}
}

// The QSDM-20 token family: R0 admits a token transaction in a block at or
// above the QSDM-20 activation height, where the token applier verifies its
// sender's signature (VerifyQSDM20Tx), and refuses it below that height or
// while QSDM-20 is off, like a contract nothing routes. R4 and the candidate
// clauses still apply to it. The applier's own gate agrees: a token
// transaction that QSDM-20 does not route is refused from the rc1120 height.
func TestTxRules_QSDM20FamilyFollowsItsActivation(t *testing.T) {
	setRC1120ForTest(t, txRulesH)
	prev := QSDM20ActivationHeight()
	t.Cleanup(func() { SetQSDM20ActivationHeight(prev) })
	sender := strings.Repeat("9", 64)
	token := func() *mempool.Tx {
		return &mempool.Tx{ID: "tok-1", Sender: sender, Fee: 0.001, Nonce: 8,
			ContractID: QSDM20ContractID, Payload: []byte(`{}`), Signature: trSig, PublicKey: trPub}
	}
	SetQSDM20ActivationHeight(0)
	if err := CheckBlockTxRules(blockOf(txRulesH, token())); txRuleOf(err) != RC1120RuleFamily {
		t.Fatalf("QSDM-20 off: got %v, want rule %q", err, RC1120RuleFamily)
	}
	const qsdm20At = txRulesH + 10
	SetQSDM20ActivationHeight(qsdm20At)
	for _, h := range []uint64{txRulesH, qsdm20At - 1} {
		if err := CheckBlockTxRules(blockOf(h, token())); txRuleOf(err) != RC1120RuleFamily {
			t.Fatalf("below the QSDM-20 height, at %d: got %v", h, err)
		}
		if err := newTxRuleScope(h).check(token()); txRuleOf(err) != RC1120RuleFamily {
			t.Fatalf("producer scope below the QSDM-20 height, at %d: got %v", h, err)
		}
	}
	for _, h := range []uint64{qsdm20At, 1 << 62} {
		if err := CheckBlockTxRules(blockOf(h, token())); err != nil {
			t.Fatalf("from the QSDM-20 height, at %d: %v", h, err)
		}
		if err := newTxRuleScope(h).check(token()); err != nil {
			t.Fatalf("producer scope from the QSDM-20 height, at %d: %v", h, err)
		}
	}
	for name, c := range map[string]struct {
		tx   *mempool.Tx
		rule string
	}{
		"negative fee": {trWith(token(), func(tx *mempool.Tx) { tx.Fee = -1 }), RC1120RuleShape},
		"NaN amount":   {trWith(token(), func(tx *mempool.Tx) { tx.Amount = math.NaN() }), RC1120RuleShape},
		"a gas limit":  {trWith(token(), func(tx *mempool.Tx) { tx.GasLimit = 1 }), "candidate_gas"},
	} {
		if err := CheckBlockTxRules(blockOf(qsdm20At, c.tx)); txRuleOf(err) != c.rule {
			t.Fatalf("%s: got %v, want rule %q", name, err, c.rule)
		}
	}
	// The applier's gate with QSDM-20 off: a token transaction takes the plain
	// path, which applies it below the rc1120 height and refuses it from it.
	SetQSDM20ActivationHeight(0)
	unrouted := func() *mempool.Tx {
		return trWith(token(), func(tx *mempool.Tx) { tx.Nonce, tx.Recipient, tx.Amount = 0, "bob", 1 })
	}
	applierAt := func(h uint64) *EnrollmentAwareApplier {
		accounts := NewAccountStore()
		accounts.Credit(sender, 10)
		a := NewEnrollmentAwareApplier(accounts, nil)
		a.SetHeightFn(func() uint64 { return h })
		return a
	}
	if err := applierAt(txRulesH).ApplyTx(unrouted()); txRuleOf(err) != RC1120RuleFamily {
		t.Fatalf("applier at the rc1120 height: %v", err)
	}
	if err := applierAt(txRulesH - 1).ApplyTx(unrouted()); err != nil {
		t.Fatalf("applier below the rc1120 height: %v", err)
	}
}

// One block's check is a pass over its transactions.
func BenchmarkCheckBlockTxRules(b *testing.B) {
	SetRC1120RulesHeight(1)
	defer SetRC1120RulesHeight(0)
	txs := []*mempool.Tx{funderHeartbeat(0)}
	for i := 0; i < 5; i++ {
		txs = append(txs, funderReward(uint64(i+1), "m", 0.5))
	}
	for i := 0; i < 94; i++ {
		txs = append(txs, trWalletTransfer())
	}
	blk := blockOf(1_320_000, txs...)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := CheckBlockTxRules(blk); err != nil {
			b.Fatal(err)
		}
	}
}
