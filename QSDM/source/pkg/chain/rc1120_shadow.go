package chain

import (
	"fmt"
	"log"
	"strings"
	"sync"
)

// Shadow mode for the rc1120 rules.
//
// Between a release that carries the rc1120 rules and their height nothing is
// refused for them. Shadow mode measures what they WOULD refuse: each block
// this node commits (seals or appends) below the rc1120 rules height, from its
// shadow-from height on, is checked against the stateless rc1120 rules as if
// they were active (EvaluateRC1120Rules: the issuance rule, the transaction
// rules R0/R3/R4 and each R4 candidate clause), and every rule it would break
// is counted. Nothing is refused and no state changes; at and above the height
// the rules themselves refuse, so shadow mode stops there.
//
// Shadow mode is off on a producer until SetRC1120ShadowFrom. cmd/qsdm sets
// its live producer's to the restored tip + 1, so a node never counts the
// history it restored (the known exceptions below 106,698, the early rewards
// the d7 driver sent as plain transfers, included). Scratch producers (receipt
// regeneration, replay tools) leave it off. The history scan applies
// EvaluateRC1120Rules to every block from height 1 instead.
//
// Expected: no refusal on any node from the release to the height. A refusal
// means an honest block would be refused at the height: find the transaction
// (the first rc1120ShadowLogLimit refused blocks are logged with it), then drop
// the candidate clause or move the height (a new release) before it binds.

// RC1120RuleIssuance names the issuance rule (R1/R2, issuance_rule.go) among
// the rc1120 rules; the transaction rules' names are in tx_rules.go.
const RC1120RuleIssuance = "issuance"

// rc1120ShadowLogLimit is how many refused blocks shadow mode logs; later ones
// are counted only.
const rc1120ShadowLogLimit = 100

// RC1120RuleNames lists the stateless rc1120 rules in the order
// EvaluateRC1120Rules reports them: the issuance rule, R0, R3, R4, then each
// R4 candidate clause in force.
func RC1120RuleNames() []string {
	return append([]string{RC1120RuleIssuance, RC1120RuleFamily, RC1120RuleTaskSignature, RC1120RuleShape},
		TxRuleCandidateClauses()...)
}

// EvaluateRC1120Rules applies the stateless rc1120 rules to blk as if they
// were active at its height, whatever height is configured: the issuance rule
// over the whole block, R0/R3/R4 and each R4 candidate clause to every
// transaction. It returns the names of the rules the block breaks, each once
// and in RC1120RuleNames order, and one refusal to report: the issuance rule's
// if the block breaks it, otherwise the first transaction refusal in block
// order (nil: none). It changes nothing. Shadow mode and the history scan use
// it.
func EvaluateRC1120Rules(blk *Block) ([]string, error) {
	if blk == nil {
		return nil, nil
	}
	hit := make(map[string]bool)
	var first error
	if err := checkBlockIssuanceIn(blk, issuanceScopeAt(blk.Height)); err != nil {
		hit[RC1120RuleIssuance] = true
		first = err
	}
	var firstTx error
	for i, tx := range blk.Transactions {
		if err := checkTxRules(tx, blk.Height); err != nil {
			hit[txRuleOfErr(err)] = true
			if firstTx == nil {
				firstTx = fmt.Errorf("block %d tx %d: %w", blk.Height, i, err)
			}
		}
		if tx == nil {
			continue
		}
		for _, c := range txRuleCandidates {
			if !c.keeps(tx) {
				hit[c.name] = true
				if firstTx == nil {
					firstTx = fmt.Errorf("block %d tx %d: %w", blk.Height, i, refuseTx(c.name, tx, "R4 candidate: "+c.what))
				}
			}
		}
	}
	if first == nil {
		first = firstTx
	}
	var broken []string
	for _, name := range RC1120RuleNames() {
		if hit[name] {
			broken = append(broken, name)
		}
	}
	return broken, first
}

func txRuleOfErr(err error) string {
	if re, ok := err.(*TxRuleError); ok {
		return re.Rule
	}
	return RC1120RuleFamily
}

// rc1120ShadowCounters are the process-wide shadow counts (one live producer
// per node commits blocks with shadow mode on).
type rc1120ShadowCounters struct {
	mu      sync.Mutex
	checked uint64
	refused uint64
	byRule  map[string]uint64
}

var rc1120Shadow rc1120ShadowCounters

// RC1120ShadowSnapshot is a point-in-time copy of the shadow counts.
type RC1120ShadowSnapshot struct {
	// BlocksChecked counts the committed blocks shadow mode evaluated.
	BlocksChecked uint64 `json:"blocks_checked"`
	// BlocksRefused counts those the rc1120 rules would refuse.
	BlocksRefused uint64 `json:"blocks_refused"`
	// ByRule counts refused blocks by rule, every rule in RC1120RuleNames
	// present (zero included). A block that breaks several rules counts
	// under each, so the values can sum to more than BlocksRefused.
	ByRule map[string]uint64 `json:"by_rule"`
}

// RC1120ShadowStats returns the process-wide shadow counts.
func RC1120ShadowStats() RC1120ShadowSnapshot {
	rc1120Shadow.mu.Lock()
	defer rc1120Shadow.mu.Unlock()
	s := RC1120ShadowSnapshot{BlocksChecked: rc1120Shadow.checked, BlocksRefused: rc1120Shadow.refused,
		ByRule: make(map[string]uint64)}
	for _, name := range RC1120RuleNames() {
		s.ByRule[name] = 0
	}
	for name, n := range rc1120Shadow.byRule {
		s.ByRule[name] = n
	}
	return s
}

// reset zeroes the counts (tests).
func (c *rc1120ShadowCounters) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checked, c.refused, c.byRule = 0, 0, nil
}

// record counts one evaluated block and returns how many refused blocks have
// been counted, this one included (0 when it breaks no rule).
func (c *rc1120ShadowCounters) record(broken []string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checked++
	if len(broken) == 0 {
		return 0
	}
	c.refused++
	if c.byRule == nil {
		c.byRule = make(map[string]uint64)
	}
	for _, name := range broken {
		c.byRule[name]++
	}
	return c.refused
}

// SetRC1120ShadowFrom turns shadow mode on for the blocks this producer
// commits at or above height from (0, the default, turns it off).
func (bp *BlockProducer) SetRC1120ShadowFrom(from uint64) {
	if bp == nil {
		return
	}
	bp.rc1120ShadowFrom.Store(from)
}

// RC1120ShadowFrom returns the first height shadow mode checks on this
// producer (0: off).
func (bp *BlockProducer) RC1120ShadowFrom() uint64 {
	if bp == nil {
		return 0
	}
	return bp.rc1120ShadowFrom.Load()
}

// rc1120GuardLogEvery is how often, in blocks, shadow mode logs the replay
// guard bases (task_guards.go); it also logs them for the block before the
// rc1120 rules height, the state the guard logs begin from.
var rc1120GuardLogEvery uint64 = 8640

// rc1120GuardBaser is the applier side of that line (EnrollmentAwareApplier).
type rc1120GuardBaser interface {
	RC1120GuardBases() (tasks, recovery string)
}

// rc1120ShadowGuardLine logs, every rc1120GuardLogEvery blocks and for the
// block before the rc1120 rules height, the task and recovery-capsule guard
// bases after block h: two nodes compare their lines to find a difference
// before the state root commits the guards. It changes no state (GuardBase
// never begins a guard log).
func (bp *BlockProducer) rc1120ShadowGuardLine(h uint64) {
	if h%rc1120GuardLogEvery != 0 && h+1 != RC1120RulesHeight() {
		return
	}
	gb, ok := bp.applier.(rc1120GuardBaser)
	if !ok {
		return
	}
	tasks, recovery := gb.RC1120GuardBases()
	log.Printf("chain: rc1120 shadow: replay guards after block %d: tasks %s recovery %s", h, tasks, recovery)
}

// rc1120ShadowCheck evaluates a block this producer has just committed, in
// shadow mode. It refuses nothing and changes no state.
func (bp *BlockProducer) rc1120ShadowCheck(blk *Block) {
	from := bp.RC1120ShadowFrom()
	if from == 0 || blk == nil || blk.Height < from || RC1120RulesActiveAt(blk.Height) {
		return
	}
	bp.rc1120ShadowGuardLine(blk.Height)
	broken, first := EvaluateRC1120Rules(blk)
	n := rc1120Shadow.record(broken)
	if n == 0 || n > rc1120ShadowLogLimit {
		return
	}
	more := ""
	if n == rc1120ShadowLogLimit {
		more = " (the last block logged; later ones are only counted)"
	}
	log.Printf("chain: rc1120 shadow: block %d (%s) would be refused at the rc1120 rules height by %s: %v; refused blocks so far %d%s",
		blk.Height, blk.Hash, strings.Join(broken, ","), first, n, more)
}
