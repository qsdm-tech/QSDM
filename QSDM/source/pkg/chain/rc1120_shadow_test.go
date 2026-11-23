package chain

import (
	"bytes"
	"errors"
	"log"
	"reflect"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// shadowDelta is the change in the process-wide shadow counts since before.
func shadowDelta(before RC1120ShadowSnapshot) (checked, refused uint64, byRule map[string]uint64) {
	now := RC1120ShadowStats()
	byRule = make(map[string]uint64)
	for name, n := range now.ByRule {
		if d := n - before.ByRule[name]; d != 0 {
			byRule[name] = d
		}
	}
	return now.BlocksChecked - before.BlocksChecked, now.BlocksRefused - before.BlocksRefused, byRule
}

// The rules are evaluated as if they were active, whatever height is set (0
// here, and a height above the block), and every rule a block breaks is named
// once, in RC1120RuleNames order. Nothing is refused or changed.
func TestEvaluateRC1120Rules_AsIfActive(t *testing.T) {
	gasTask := trWith(trTask(), func(tx *mempool.Tx) { tx.GasLimit = 1 })
	blk := blockOf(50,
		funderHeartbeat(0),
		&mempool.Tx{ID: "alice-to-outsider", Sender: "alice", Recipient: "outsider", Amount: 100},
		funderReward(1, "overpaid", 90_000_001),
		gasTask,
		&mempool.Tx{ID: "bob-to-outsider", Sender: "bob", Recipient: "outsider", Amount: 1})
	want := []string{RC1120RuleIssuance, RC1120RuleFamily, "candidate_task_gas", "candidate_gas"}
	for _, h := range []uint64{0, 100} {
		SetRC1120RulesHeight(h)
		broken, first := EvaluateRC1120Rules(blk)
		if !reflect.DeepEqual(broken, want) || !errors.Is(first, ErrIssuanceRule) {
			t.Fatalf("height set to %d: broken %v, first %v; want %v and the issuance refusal", h, broken, first, want)
		}
		if err := CheckBlockTxRules(blk); err != nil {
			t.Fatalf("height set to %d: the block check refused below the height: %v", h, err)
		}
	}
	SetRC1120RulesHeight(0)
	if broken, first := EvaluateRC1120Rules(blockOf(7, funderHeartbeat(0), trWalletTransfer(), trTask())); broken != nil || first != nil {
		t.Fatalf("a clean block: %v %v", broken, first)
	}
	if broken, first := EvaluateRC1120Rules(nil); broken != nil || first != nil {
		t.Fatalf("nil block: %v %v", broken, first)
	}
	// Without a funder transaction the first refusal is the first broken transaction.
	_, first := EvaluateRC1120Rules(blockOf(9, trTask(), trWith(trTask(), func(tx *mempool.Tx) { tx.Signature = "" })))
	if txRuleOf(first) != RC1120RuleTaskSignature || !strings.Contains(first.Error(), "block 9 tx 1") {
		t.Fatalf("first refusal: %v", first)
	}
	// Every refused shape is reported under its rule.
	for _, c := range refusedTxShapes() {
		broken, _ := EvaluateRC1120Rules(blockOf(txRulesH, c.tx))
		found := false
		for _, name := range broken {
			found = found || name == c.rule
		}
		if !found {
			t.Errorf("%s: broken %v, want %s among them", c.name, broken, c.rule)
		}
	}
	if got, want := RC1120RuleNames(), append([]string{"issuance", "tx_family", "task_signature", "tx_shape"},
		TxRuleCandidateClauses()...); !reflect.DeepEqual(got, want) {
		t.Fatalf("rule names %v, want %v", got, want)
	}
}

// What the history scan sees with every block evaluated (shadow-from 1): the
// sampled live blocks above the early d7 driver era break nothing; the early
// rewards the d7 driver sent as plain transfers and the genesis seed break the
// issuance rule and R0.
func TestEvaluateRC1120Rules_LiveHistorySamples(t *testing.T) {
	SetRC1120RulesHeight(0)
	var clean, legacy int
	for _, s := range loadLiveSamples(t) {
		broken, _ := EvaluateRC1120Rules(&Block{Height: s.Height, Transactions: s.Transactions})
		var sum float64
		for _, tx := range s.Transactions {
			sum += tx.Amount
		}
		if s.Height <= 106_697 && sum > 0 {
			if !reflect.DeepEqual(broken, []string{RC1120RuleIssuance, RC1120RuleFamily}) {
				t.Errorf("height %d: %v", s.Height, broken)
			}
			legacy++
			continue
		}
		if broken != nil {
			t.Errorf("height %d: %v", s.Height, broken)
		}
		clean++
	}
	if clean < 300 || legacy == 0 {
		t.Fatalf("%d clean, %d legacy", clean, legacy)
	}
}

// Below the rc1120 height the producer refuses nothing: with shadow mode on it
// seals the plain transfer and the over-schedule reward the rules would refuse
// (and pays them), and counts each block it checked and each rule broken. The
// block below the shadow-from height is not checked.
func TestRC1120Shadow_ProducerCountsAndRefusesNothing(t *testing.T) {
	for _, h := range []uint64{0, 100} { // never, and a height not reached
		SetRC1120RulesHeight(h)
		p := newIssuanceNode(t)
		p.bp.SetRC1120ShadowFrom(1)
		before := RC1120ShadowStats()
		p.produce(t, funderHeartbeat(0))
		b1 := p.produce(t, &mempool.Tx{ID: "alice-pays", Sender: "alice", Recipient: "bob", Amount: 1})
		b2 := p.produce(t, funderReward(1, "overpaid", 90_000_001))
		p.produce(t, funderReward(2, "miner", scheduleCell))
		if len(b1.Transactions) != 1 || len(b2.Transactions) != 1 || balanceOf(p.accounts, "bob") != 1 ||
			balanceOf(p.accounts, "overpaid") != 90_000_001 {
			t.Fatalf("height %d: shadow mode refused something", h)
		}
		checked, refused, byRule := shadowDelta(before)
		if checked != 3 || refused != 2 || !reflect.DeepEqual(byRule, map[string]uint64{RC1120RuleFamily: 1, RC1120RuleIssuance: 1}) {
			t.Fatalf("height %d: checked %d, refused %d, by rule %v", h, checked, refused, byRule)
		}
	}
	SetRC1120RulesHeight(0)
}

// A follower appends what the rules would refuse below their height and counts
// it. From the height the rules bind: a clean block is appended and no longer
// counted, and a block they refuse is refused. A block offered again is
// counted once.
func TestRC1120Shadow_FollowerCountsBelowTheHeight(t *testing.T) {
	SetRC1120RulesHeight(0) // a producer with the rules removed
	p := newIssuanceNode(t)
	blocks := []*Block{
		p.produce(t, funderHeartbeat(0)),
		p.produce(t, &mempool.Tx{ID: "alice-pays", Sender: "alice", Recipient: "bob", Amount: 1}),
		p.produce(t, funderReward(1, "miner", scheduleCell)),
	}
	// From the height a block's root commits the replay guards
	// (task_guards.go), so the clean block there comes from a producer that
	// has the height; the refused one is refused before any replay.
	SetRC1120RulesHeight(3)
	blocks = append(blocks, p.produce(t, trWith(funderHeartbeat(2), func(tx *mempool.Tx) { tx.ID = "heartbeat-2" })))
	SetRC1120RulesHeight(0)
	blocks = append(blocks, p.produce(t, &mempool.Tx{ID: "alice-pays-2", Sender: "alice", Recipient: "bob", Amount: 1, Nonce: 1}))
	setRC1120ForTest(t, 3)
	f := newIssuanceNode(t)
	f.bp.SetRC1120ShadowFrom(1)
	before := RC1120ShadowStats()
	for _, b := range blocks[:4] {
		if err := f.bp.TryAppendExternalBlock(b); err != nil {
			t.Fatalf("height %d: %v", b.Height, err)
		}
	}
	if err := f.bp.TryAppendExternalBlock(blocks[1]); err != nil {
		t.Fatalf("offered again: %v", err)
	}
	if err := f.bp.TryAppendExternalBlock(blocks[4]); txRuleOf(err) != RC1120RuleFamily {
		t.Fatalf("height 4, above the rules' height: %v", err)
	}
	checked, refused, byRule := shadowDelta(before)
	if checked != 2 || refused != 1 || !reflect.DeepEqual(byRule, map[string]uint64{RC1120RuleFamily: 1}) {
		t.Fatalf("checked %d, refused %d, by rule %v", checked, refused, byRule)
	}
	if balanceOf(f.accounts, "bob") != 1 || f.bp.TipHeight() != 3 {
		t.Fatalf("bob %v, tip %d", balanceOf(f.accounts, "bob"), f.bp.TipHeight())
	}
}

// Shadow mode is off until SetRC1120ShadowFrom, and starts at its height: the
// blocks a node had before (the boot tip + 1 rule) are never counted.
func TestRC1120Shadow_OffByDefaultAndStartsAtItsHeight(t *testing.T) {
	SetRC1120RulesHeight(0)
	p := newIssuanceNode(t)
	if p.bp.RC1120ShadowFrom() != 0 {
		t.Fatal("shadow mode on by default")
	}
	before := RC1120ShadowStats()
	p.produce(t, funderHeartbeat(0))
	p.produce(t, &mempool.Tx{ID: "alice-pays", Sender: "alice", Recipient: "bob", Amount: 1})
	if checked, refused, _ := shadowDelta(before); checked != 0 || refused != 0 {
		t.Fatalf("off: checked %d, refused %d", checked, refused)
	}
	p.bp.SetRC1120ShadowFrom(p.bp.TipHeight() + 1)
	if p.bp.RC1120ShadowFrom() != 2 {
		t.Fatalf("shadow from %d", p.bp.RC1120ShadowFrom())
	}
	p.produce(t, &mempool.Tx{ID: "alice-pays-2", Sender: "alice", Recipient: "bob", Amount: 1, Nonce: 1})
	if checked, refused, _ := shadowDelta(before); checked != 1 || refused != 1 {
		t.Fatalf("from the boot tip + 1: checked %d, refused %d", checked, refused)
	}
	p.bp.SetRC1120ShadowFrom(0)
	p.produce(t, &mempool.Tx{ID: "alice-pays-3", Sender: "alice", Recipient: "bob", Amount: 1, Nonce: 2})
	if checked, _, _ := shadowDelta(before); checked != 1 {
		t.Fatalf("turned off again: checked %d", checked)
	}
}

// The first rc1120ShadowLogLimit refused blocks are logged with the rules and
// the refusal; later ones are counted only.
func TestRC1120Shadow_LogsTheFirstRefusedBlocks(t *testing.T) {
	SetRC1120RulesHeight(0)
	rc1120Shadow.reset()
	t.Cleanup(rc1120Shadow.reset)
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	bp := &BlockProducer{}
	bp.SetRC1120ShadowFrom(1)
	for h := uint64(1); h <= rc1120ShadowLogLimit+2; h++ {
		bp.rc1120ShadowCheck(&Block{Height: h, Hash: "hash", Transactions: []*mempool.Tx{
			{ID: "to-outsider", Sender: "alice", Recipient: "outsider", Amount: 1}}})
	}
	bp.rc1120ShadowCheck(&Block{Height: 500, Transactions: []*mempool.Tx{funderHeartbeat(0)}})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != rc1120ShadowLogLimit {
		t.Fatalf("%d log lines, want %d", len(lines), rc1120ShadowLogLimit)
	}
	if !strings.Contains(lines[0], "rc1120 shadow: block 1 (hash) would be refused") ||
		!strings.Contains(lines[0], "by tx_family") || !strings.Contains(lines[0], `"to-outsider"`) ||
		!strings.Contains(lines[rc1120ShadowLogLimit-1], "later ones are only counted") {
		t.Fatalf("log lines:\n%s\n...\n%s", lines[0], lines[len(lines)-1])
	}
	s := RC1120ShadowStats()
	if s.BlocksChecked != rc1120ShadowLogLimit+3 || s.BlocksRefused != rc1120ShadowLogLimit+2 ||
		s.ByRule[RC1120RuleFamily] != rc1120ShadowLogLimit+2 || s.ByRule[RC1120RuleIssuance] != 0 {
		t.Fatalf("stats %+v", s)
	}
	if len(s.ByRule) != len(RC1120RuleNames()) {
		t.Fatalf("by rule %v: every rule must be present", s.ByRule)
	}
}
