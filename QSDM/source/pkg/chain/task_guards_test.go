package chain

// The task and recovery-capsule replay guards in the block state root
// (task_guards.go; the rc1120 rules).

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

// guardSeedSigner signs task actions with a fixed ML-DSA-87 key, so the
// fixture's addresses, and with them its state roots, never change.
type guardSeedSigner struct {
	priv        *mldsa87.PrivateKey
	pub, sender string
}

func newGuardSeedSigner(t *testing.T, fill byte) *guardSeedSigner {
	t.Helper()
	var seed [mldsa87.SeedSize]byte
	for i := range seed {
		seed[i] = fill
	}
	pub, priv := mldsa87.NewKeyFromSeed(&seed)
	raw, err := pub.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return &guardSeedSigner{priv: priv, pub: hex.EncodeToString(raw), sender: hex.EncodeToString(sum[:])}
}

func (s *guardSeedSigner) tx(t *testing.T, a TaskAction) *mempool.Tx {
	t.Helper()
	a.Sender = s.sender
	msg, err := CanonicalTaskActionSigningBytes(a)
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(s.priv, msg, nil, false, sig); err != nil {
		t.Fatal(err)
	}
	return taskTx(t, a, hex.EncodeToString(sig), s.pub)
}

type guardStep struct {
	who int // 0: signer A, 1: signer B
	a   TaskAction
}

// guardFixtureSteps are the task actions of blocks 1..7 of the fixture chain
// (block 0 is a heartbeat). Each sender's nonces follow its account nonce.
func guardFixtureSteps() [][]guardStep {
	act := func(id, task, action string, amount float64, nonce uint64, sec int) TaskAction {
		return TaskAction{ID: id, TaskID: task, Action: action, Amount: amount, Nonce: nonce,
			Timestamp: fmt.Sprintf("2026-11-23T00:00:%02dZ", sec)}
	}
	return [][]guardStep{
		{{0, act("a-stake-1", "task-1", "stake", 5, 0, 1)}},
		{{0, act("a-start-1", "task-1", "start", 0, 1, 2)}, {1, act("b-stake-1", "task-1", "stake", 3, 0, 3)}},
		{{1, act("b-fund-2", "task-2", "fund", 2, 1, 4)}, {0, act("a-stop-1", "task-1", "stop", 0, 2, 5)}},
		{{0, act("a-stake-2", "task-2", "stake", 1, 3, 6)}},
		{{1, act("b-start-1", "task-1", "start", 0, 2, 7)}},
		{{0, act("a-unstake-1", "task-1", "unstake", 1, 4, 8)}},
		{{1, act("b-stop-1", "task-1", "stop", 0, 3, 9)}},
	}
}

// guardFixtureGoldens are the fixture's block state roots as the code before
// the guard roots computed them (taken from the tree before this change).
// Every root below the
// rc1120 rules height must stay byte-identical.
var guardFixtureGoldens = []string{
	"7a7a51db2f5e30f32ddbe16c75b639277ff247059def9664645bfc6ce10fe963",
	"691f4fafacb9abb6773dde06fdb4a80acd70a5bfc1ef6d99433e519bddac7ee3",
	"68d254ab880a594dba5535ae4289733cb4fd4a726f617d953a611d75dbe9a654",
	"c98b8fb819b289c31ca64475c10d80be879c5f88ec005a1dbc3191edbb28badb",
	"130e32bc1187b5796f28948ce0c517f54bf0eccca9e4d94cfd6610b65ca5850b",
	"e4b3570418a34d20602e3a7903ccddb795f01d7a1eab09cf1108f0e448e23f01",
	"a8f8a11ba7c9a6a135fb9cc91abfa002fc719c15e5dab447ccfc9dd703c8eba2",
	"ea5a987855f9826d9000a105554dcbfc10f5c54fc16b16bec37e2dfd31600edd",
}

// guardFixture is the fixture chain as one producer sealed it, with the
// production applier shape (an EnrollmentAwareApplier with the task and
// recovery stores).
type guardFixture struct {
	node     *issuanceNode
	tasks    *TaskStateStore
	recovery *RecoveryCapsuleStateStore
	signers  []*guardSeedSigner
	blocks   []*Block
}

func newGuardNode(t *testing.T) (*issuanceNode, *TaskStateStore, *RecoveryCapsuleStateStore) {
	t.Helper()
	n := newIssuanceNode(t)
	tasks, recovery := NewTaskStateStore(), NewRecoveryCapsuleStateStore()
	aware := n.bp.applier.(*EnrollmentAwareApplier)
	aware.SetTaskStateStore(tasks)
	aware.SetRecoveryCapsuleStateStore(recovery)
	return n, tasks, recovery
}

// newGuardFollower is a node in the fixture's initial state.
func newGuardFollower(t *testing.T, signers []*guardSeedSigner) (*issuanceNode, *TaskStateStore) {
	t.Helper()
	n, tasks, _ := newGuardNode(t)
	for _, s := range signers {
		n.accounts.Credit(s.sender, 100)
	}
	return n, tasks
}

func buildGuardFixture(t *testing.T) *guardFixture {
	t.Helper()
	n, tasks, recovery := newGuardNode(t)
	f := &guardFixture{node: n, tasks: tasks, recovery: recovery,
		signers: []*guardSeedSigner{newGuardSeedSigner(t, 0xa1), newGuardSeedSigner(t, 0xb2)}}
	for _, s := range f.signers {
		n.accounts.Credit(s.sender, 100)
	}
	f.blocks = append(f.blocks, n.produce(t, funderHeartbeat(0)))
	for i, steps := range guardFixtureSteps() {
		var txs []*mempool.Tx
		for _, st := range steps {
			txs = append(txs, f.signers[st.who].tx(t, st.a))
		}
		blk := n.produce(t, txs...)
		if len(blk.Transactions) != len(txs) {
			t.Fatalf("height %d: %d of %d txs sealed", i+1, len(blk.Transactions), len(txs))
		}
		f.blocks = append(f.blocks, blk)
	}
	return f
}

// --- the commitment as task_guards.go defines it, written out again here, so the
// tests do not check the code against itself ---

func refPutStr(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func refTaskGuardBase(ids []string, nonces map[string]uint64) [32]byte {
	b := []byte("qsdm/task-guards/v1\x00")
	ids = append([]string(nil), ids...)
	sort.Strings(ids)
	b = binary.AppendUvarint(b, uint64(len(ids)))
	for _, id := range ids {
		b = refPutStr(b, id)
	}
	senders := make([]string, 0, len(nonces))
	for s := range nonces {
		senders = append(senders, s)
	}
	sort.Strings(senders)
	b = binary.AppendUvarint(b, uint64(len(senders)))
	for _, s := range senders {
		b = binary.BigEndian.AppendUint64(refPutStr(b, s), nonces[s])
	}
	return sha256.Sum256(b)
}

func refTaskGuardNote(acc [32]byte, id, sender string, nonce uint64) [32]byte {
	b := append([]byte(nil), acc[:]...)
	b = binary.BigEndian.AppendUint64(refPutStr(refPutStr(b, id), sender), nonce)
	return sha256.Sum256(b)
}

func refRecoveryGuardBase(ids []string) [32]byte {
	b := []byte("qsdm/recovery-guards/v1\x00")
	ids = append([]string(nil), ids...)
	sort.Strings(ids)
	b = binary.AppendUvarint(b, uint64(len(ids)))
	for _, id := range ids {
		b = refPutStr(b, id)
	}
	return sha256.Sum256(b)
}

func refRecoveryGuardNote(acc [32]byte, id string) [32]byte {
	return sha256.Sum256(refPutStr(append([]byte(nil), acc[:]...), id))
}

func refFoldGuards(root, tasks, recovery string) string {
	sum := sha256.Sum256([]byte("state:" + root + "\nguards:" + tasks + ":" + recovery))
	return hex.EncodeToString(sum[:])
}

// refGuardWrite is one applied task action: its guard write at height.
type refGuardWrite struct {
	height     uint64
	id, sender string
	nonce      uint64
}

// refTaskGuardRoot is the task guard commitment after writes (in order) with
// the rules from height from: the maps as they stood before the first write at
// or above it, then each write from there noted.
func refTaskGuardRoot(writes []refGuardWrite, from uint64) string {
	var ids []string
	nonces := map[string]uint64{}
	var acc [32]byte
	begun := false
	for _, w := range writes {
		if w.height >= from {
			if !begun {
				acc, begun = refTaskGuardBase(ids, nonces), true
			}
			acc = refTaskGuardNote(acc, w.id, w.sender, w.nonce)
		}
		ids = append(ids, w.id)
		if w.nonce > 0 {
			nonces[w.sender] = w.nonce
		}
	}
	if !begun {
		acc = refTaskGuardBase(ids, nonces)
	}
	return hex.EncodeToString(acc[:])
}

func emptyRecoveryRef() string {
	b := refRecoveryGuardBase(nil)
	return hex.EncodeToString(b[:])
}

// taskWritesOf lists the task actions of blocks, in block and tx order.
func taskWritesOf(t *testing.T, blocks []*Block) []refGuardWrite {
	t.Helper()
	var out []refGuardWrite
	for _, b := range blocks {
		for _, tx := range b.Transactions {
			if tx == nil || tx.ContractID != TaskContractID {
				continue
			}
			a, err := DecodeTaskActionTx(tx)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, refGuardWrite{height: b.Height, id: a.ID, sender: a.Sender, nonce: a.Nonce})
		}
	}
	return out
}

// guardStakeTx is an unsigned task stake (the stores do not check signatures;
// the applier does).
func guardStakeTx(t *testing.T, id, sender string, nonce uint64) *mempool.Tx {
	t.Helper()
	return taskTx(t, TaskAction{ID: id, Sender: sender, TaskID: "task-1", Action: "stake", Amount: 1, Nonce: nonce,
		Timestamp: "2026-11-23T00:00:00Z"}, "", "")
}

// blockRootAt is the block state root of an applier holding only tasks (and
// an empty account store), read at height h.
func blockRootAt(tasks *TaskStateStore, h uint64) string {
	a := NewEnrollmentAwareApplier(NewAccountStore(), nil)
	a.SetTaskStateStore(tasks)
	a.SetStateRootHeight(h)
	return a.StateRoot()
}

// Below the rc1120 rules height every block root of the fixture chain is the
// one the code before the guard roots computed (with the height unset, with
// it far above, and below it when it falls inside the chain). From the height
// each root is that root with the guards folded in last, the task guards being
// the maps as they stood at the end of the block before the height plus every
// write since (the reference above). A follower replaying the chain agrees at
// every height.
func TestTaskGuards_RootsBelowTheHeightAreByteIdentical(t *testing.T) {
	for _, h := range []uint64{0, 1_320_000, 4, 1} {
		t.Run(fmt.Sprintf("height=%d", h), func(t *testing.T) {
			setRC1120ForTest(t, h)
			f := buildGuardFixture(t)
			if len(f.blocks) != len(guardFixtureGoldens) {
				t.Fatalf("%d blocks", len(f.blocks))
			}
			for i, b := range f.blocks {
				if !RC1120RulesActiveAt(b.Height) {
					if b.StateRoot != guardFixtureGoldens[i] {
						t.Fatalf("block %d below the height: root %s, before the change %s", b.Height, b.StateRoot, guardFixtureGoldens[i])
					}
					continue
				}
				want := refFoldGuards(guardFixtureGoldens[i], refTaskGuardRoot(taskWritesOf(t, f.blocks[:i+1]), h), emptyRecoveryRef())
				if b.StateRoot != want {
					t.Fatalf("block %d at/above the height: root %s, want %s", b.Height, b.StateRoot, want)
				}
			}
			fol, _ := newGuardFollower(t, f.signers)
			for _, b := range f.blocks {
				if err := fol.bp.TryAppendExternalBlock(b); err != nil {
					t.Fatalf("follower, block %d: %v", b.Height, err)
				}
			}
		})
	}
}

// End to end: a follower whose task replay guards differ from the chain's
// (here it lost one action ID and one sender nonce before the height, as a
// node whose rebuilt history skipped an action) appends the chain while the
// rules are off: no root covers the maps. From the rc1120 height it refuses
// the first block at the height, and its tip does not move.
func TestTaskGuards_FollowerWithDifferentGuardsIsRefusedAtTheHeight(t *testing.T) {
	const h = 4
	for _, rules := range []uint64{0, h} {
		for _, lose := range []string{"action id", "sender nonce"} {
			setRC1120ForTest(t, rules)
			f := buildGuardFixture(t)
			fol, tasks := newGuardFollower(t, f.signers)
			for _, b := range f.blocks[:h] {
				if err := fol.bp.TryAppendExternalBlock(b); err != nil {
					t.Fatalf("block %d: %v", b.Height, err)
				}
			}
			tasks.mu.Lock()
			if lose == "action id" {
				delete(tasks.actionIDs, "a-stake-1")
			} else {
				tasks.senderNonce[f.signers[1].sender]--
			}
			tasks.mu.Unlock()
			err := fol.bp.TryAppendExternalBlock(f.blocks[h])
			if rules == 0 {
				if err != nil {
					t.Fatalf("rules off, lost %s: %v (with the rules off the block is appended)", lose, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), "state_root mismatch") || fol.bp.TipHeight() != h-1 {
				t.Fatalf("lost %s: err %v, tip %d; want the block at the height refused", lose, err, fol.bp.TipHeight())
			}
		}
	}
}

// The first note at or above the height begins the log from the maps as they
// stood BEFORE that write (the end of the block before the height); later
// writes are folded in order; an action that is refused (a repeated ID or a
// used nonce) writes nothing and notes nothing.
func TestTaskGuards_TheLogBeginsBeforeTheFirstWrite(t *testing.T) {
	setRC1120ForTest(t, 10)
	s := NewTaskStateStore()
	var writes []refGuardWrite
	apply := func(id, sender string, nonce, h uint64) {
		t.Helper()
		if err := s.ApplyHistoricalTx(guardStakeTx(t, id, sender, nonce), h); err != nil {
			t.Fatalf("%s at %d: %v", id, h, err)
		}
		writes = append(writes, refGuardWrite{height: h, id: id, sender: sender, nonce: nonce})
	}
	apply("alice-0", "alice", 0, 8) // nonce 0: no sender nonce is written
	apply("alice-1", "alice", 1, 9)
	apply("bob-4", "bob", 4, 9)
	if s.guard.init {
		t.Fatal("a write below the height began the log")
	}
	apply("alice-2", "alice", 2, 10)
	if !s.guard.init {
		t.Fatal("the first write at the height did not begin the log")
	}
	if got, want := s.GuardRoot(), refTaskGuardRoot(writes, 10); got != want {
		t.Fatalf("guard root %s, want %s (base = the maps before the first write at the height)", got, want)
	}
	apply("carol-0", "carol", 0, 11)
	apply("bob-5", "bob", 5, 12)
	want := refTaskGuardRoot(writes, 10)
	if got := s.GuardRoot(); got != want {
		t.Fatalf("guard root %s, want %s", got, want)
	}
	for _, refused := range []struct {
		tx  *mempool.Tx
		err error
	}{
		{guardStakeTx(t, "alice-2", "alice", 9), ErrDuplicateTaskAction},
		{guardStakeTx(t, "bob-again", "bob", 5), ErrTaskActionNonceReplay},
	} {
		if err := s.ApplyHistoricalTx(refused.tx, 13); !errors.Is(err, refused.err) {
			t.Fatalf("%s: %v, want %v", refused.tx.ID, err, refused.err)
		}
		if got := s.GuardRoot(); got != want {
			t.Fatalf("a refused action changed the guard root")
		}
	}
	// The live (economic) path notes as the boot path does.
	accounts := NewAccountStore()
	accounts.Credit("alice", 10)
	for n := uint64(0); n < 3; n++ { // alice's account nonce to 3
		if err := accounts.ChargeAndBumpNonce("alice", 0, n); err != nil {
			t.Fatal(err)
		}
	}
	live := NewTaskStateStore()
	for _, w := range writes {
		tx := guardStakeTx(t, w.id, w.sender, w.nonce)
		if err := live.ApplyHistoricalTx(tx, w.height); err != nil {
			t.Fatal(err)
		}
	}
	if err := live.ApplyEconomicTxAtHeight(guardStakeTx(t, "alice-3", "alice", 3), accounts, 14); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyHistoricalTx(guardStakeTx(t, "alice-3", "alice", 3), 14); err != nil {
		t.Fatal(err)
	}
	if live.GuardRoot() != s.GuardRoot() {
		t.Fatal("the economic path and the boot path disagree")
	}
}

// Below the height, and with the height unset, nothing is noted at any
// height: the log never begins (so no root can change).
func TestTaskGuards_NothingIsNotedBelowTheHeight(t *testing.T) {
	for _, rules := range []uint64{0, 1_000_000} {
		setRC1120ForTest(t, rules)
		s := NewTaskStateStore()
		var writes []refGuardWrite
		for i, h := range []uint64{1, 999_999, 5_000_000_000} {
			if rules != 0 && h >= rules {
				continue
			}
			id := fmt.Sprintf("id-%d", i)
			if err := s.ApplyHistoricalTx(guardStakeTx(t, id, "alice", uint64(i+1)), h); err != nil {
				t.Fatal(err)
			}
			writes = append(writes, refGuardWrite{height: h, id: id, sender: "alice", nonce: uint64(i + 1)})
		}
		if s.guard.init {
			t.Fatalf("rules height %d: a guard log began", rules)
		}
		// GuardBase is the maps as they stand.
		if got, want := s.GuardBase(), refTaskGuardRoot(writes, ^uint64(0)); got != want {
			t.Fatalf("guard base %s, want %s", got, want)
		}
	}
}

// Every clone path carries the log: ChainReplayClone, RestoreFromChainReplay
// (a snapshot taken before the log began restores a log not begun), the
// applier's clone and restore, and the economic path's own restore after a
// refused action.
func TestTaskGuards_ClonesAndRestoresCarryTheLog(t *testing.T) {
	setRC1120ForTest(t, 10)
	apply := func(s *TaskStateStore, id string, nonce, h uint64) {
		t.Helper()
		if err := s.ApplyHistoricalTx(guardStakeTx(t, id, "alice", nonce), h); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	s := NewTaskStateStore()
	apply(s, "below", 1, 9)
	apply(s, "at", 2, 10)
	c := s.ChainReplayClone().(*TaskStateStore)
	if c.GuardRoot() != s.GuardRoot() {
		t.Fatal("ChainReplayClone lost the log")
	}
	apply(s, "above", 3, 11)
	apply(c, "above", 3, 11)
	if c.GuardRoot() != s.GuardRoot() {
		t.Fatal("a clone and its source diverged on the same write")
	}

	snap := s.ChainReplayClone()
	before := s.GuardRoot()
	apply(s, "later", 4, 12)
	if s.GuardRoot() == before {
		t.Fatal("a write at or above the height did not change the guard root")
	}
	if err := s.RestoreFromChainReplay(snap); err != nil {
		t.Fatal(err)
	}
	if s.GuardRoot() != before {
		t.Fatal("RestoreFromChainReplay did not bring the log back")
	}

	fresh := NewTaskStateStore()
	apply(fresh, "below", 1, 9)
	notBegun := fresh.ChainReplayClone()
	apply(fresh, "at", 2, 10)
	if err := fresh.RestoreFromChainReplay(notBegun); err != nil {
		t.Fatal(err)
	}
	if fresh.guard.init {
		t.Fatal("restoring a snapshot taken before the log began left a log begun")
	}
	apply(fresh, "at", 2, 10)
	other := NewTaskStateStore()
	apply(other, "below", 1, 9)
	apply(other, "at", 2, 10)
	if fresh.GuardRoot() != other.GuardRoot() {
		t.Fatal("a restored store and a store that never diverged disagree")
	}

	// The applier's clone and restore.
	aware := NewEnrollmentAwareApplier(NewAccountStore(), nil)
	aware.SetTaskStateStore(s)
	aware.SetRecoveryCapsuleStateStore(NewRecoveryCapsuleStateStore())
	aware.SetStateRootHeight(12)
	root := aware.StateRoot()
	ac := aware.ChainReplayClone().(*EnrollmentAwareApplier)
	if ac.StateRoot() != root {
		t.Fatal("the applier's clone lost the log")
	}
	apply(ac.TaskStateStore(), "clone-only", 5, 12)
	if ac.StateRoot() == root {
		t.Fatal("a write at the height did not change the block root")
	}
	if err := ac.RestoreFromChainReplay(aware.ChainReplayClone()); err != nil {
		t.Fatal(err)
	}
	if ac.StateRoot() != root {
		t.Fatal("the applier's restore did not bring the log back")
	}

	// The economic path restores the store, log included, when the action
	// fails after its charge (a repeated action ID).
	accounts := NewAccountStore()
	accounts.Credit("erin", 10)
	e := NewTaskStateStore()
	first := taskTx(t, TaskAction{ID: "erin-1", Sender: "erin", TaskID: "task-1", Action: "stake", Amount: 1,
		Timestamp: "2026-11-23T00:00:00Z"}, "", "")
	if err := e.ApplyEconomicTxAtHeight(first, accounts, 10); err != nil {
		t.Fatal(err)
	}
	r1 := e.GuardRoot()
	again := taskTx(t, TaskAction{ID: "erin-1", Sender: "erin", TaskID: "task-1", Action: "stake", Amount: 1, Nonce: 1,
		Timestamp: "2026-11-23T00:00:01Z"}, "", "")
	if err := e.ApplyEconomicTxAtHeight(again, accounts, 11); !errors.Is(err, ErrDuplicateTaskAction) {
		t.Fatalf("repeated action ID: %v", err)
	}
	if e.GuardRoot() != r1 {
		t.Fatal("a refused economic action changed the guard root")
	}
	if acc, _ := accounts.Get("erin"); acc.Nonce != 1 {
		t.Fatalf("account nonce %d after the refused action", acc.Nonce)
	}
}

// The recovery-capsule store: its action IDs are noted from the height (base
// = the IDs before the first write at the height), on the live and the boot
// path alike; a refused registration notes nothing; clones and restores carry
// the log; the applier passes its block height, and with the rules height set
// and no height function it refuses (as the task branch always does) instead
// of applying unnoted.
func TestRecoveryGuards_NotedFromTheHeightOnEveryPath(t *testing.T) {
	setRC1120ForTest(t, 10)
	w := newRecoveryTestWallet(t)
	accounts := NewAccountStore()
	accounts.Credit(w.address, 1)
	tx0 := signedRecoveryCapsuleTx(t, w, "rec-0", 0)
	tx1 := signedRecoveryCapsuleTx(t, w, "rec-1", 1)
	s := NewRecoveryCapsuleStateStore()
	if err := s.ApplyEconomicTxAtHeight(tx0, accounts, 9); err != nil {
		t.Fatal(err)
	}
	if s.guard.init {
		t.Fatal("a registration below the height began the log")
	}
	if err := s.ApplyEconomicTxAtHeight(tx1, accounts, 10); err != nil {
		t.Fatal(err)
	}
	wantAcc := refRecoveryGuardNote(refRecoveryGuardBase([]string{"rec-0"}), "rec-1")
	want := hex.EncodeToString(wantAcc[:])
	if got := s.GuardRoot(); got != want {
		t.Fatalf("recovery guard root %s, want %s", got, want)
	}
	if err := s.ApplyEconomicTxAtHeight(signedRecoveryCapsuleTx(t, w, "rec-1", 2), accounts, 11); !errors.Is(err, ErrDuplicateRecoveryAction) {
		t.Fatalf("repeated ID: %v", err)
	}
	if s.GuardRoot() != want {
		t.Fatal("a refused registration changed the guard root")
	}
	boot := NewRecoveryCapsuleStateStore()
	if err := boot.ApplyHistoricalTx(tx0, 9); err != nil {
		t.Fatal(err)
	}
	if err := boot.ApplyHistoricalTx(tx1, 10); err != nil {
		t.Fatal(err)
	}
	if boot.GuardRoot() != want {
		t.Fatal("the boot path and the live path disagree")
	}
	c := s.ChainReplayClone().(*RecoveryCapsuleStateStore)
	if c.GuardRoot() != want {
		t.Fatal("ChainReplayClone lost the log")
	}
	tx2 := signedRecoveryCapsuleTx(t, w, "rec-2", 2)
	if err := s.ApplyEconomicTxAtHeight(tx2, accounts, 12); err != nil {
		t.Fatal(err)
	}
	if s.GuardRoot() == want {
		t.Fatal("a registration at or above the height did not change the guard root")
	}
	if err := s.RestoreFromChainReplay(c); err != nil {
		t.Fatal(err)
	}
	if s.GuardRoot() != want {
		t.Fatal("RestoreFromChainReplay did not bring the log back")
	}

	// The applier.
	acc2 := NewAccountStore()
	acc2.Credit(w.address, 1)
	store := NewRecoveryCapsuleStateStore()
	a := NewEnrollmentAwareApplier(acc2, nil)
	a.SetRecoveryCapsuleStateStore(store)
	if err := a.ApplyTx(tx0); !errors.Is(err, ErrEnrollmentHeightUnset) {
		t.Fatalf("no height function with the rules height set: %v", err)
	}
	SetRC1120RulesHeight(0)
	if err := a.ApplyTx(tx0); err != nil {
		t.Fatalf("no height function, rules height unset (as before): %v", err)
	}
	SetRC1120RulesHeight(10)
	a.SetHeightFn(func() uint64 { return 10 })
	if err := a.ApplyTx(tx1); err != nil {
		t.Fatal(err)
	}
	if store.GuardRoot() != want {
		t.Fatal("the applier did not pass the block height to the recovery store")
	}
}

// The guard fold is the last fold: after the enrollment fold, over the root
// every other fold produced; below the height the root is that root.
func TestTaskGuards_FoldIsLastAfterTheEnrollmentFold(t *testing.T) {
	prev := EnrollmentStateRootActivationHeight()
	t.Cleanup(func() { SetEnrollmentStateRootActivationHeight(prev) })
	SetEnrollmentStateRootActivationHeight(1)
	const h = 10
	accounts := NewAccountStore()
	accounts.Credit("alice", 7)
	state := enrollment.NewInMemoryState()
	state.MarkEvidenceSeen(sha256.Sum256([]byte("evidence")))
	a := NewEnrollmentAwareApplier(accounts, NewEnrollmentApplier(accounts, state))
	tasks := NewTaskStateStore()
	a.SetTaskStateStore(tasks)
	a.SetRecoveryCapsuleStateStore(NewRecoveryCapsuleStateStore())
	setRC1120ForTest(t, h)
	var writes []refGuardWrite
	for i, id := range []string{"t-1", "t-2"} {
		if err := tasks.ApplyHistoricalTx(guardStakeTx(t, id, "alice", uint64(i+1)), h-1); err != nil {
			t.Fatal(err)
		}
		writes = append(writes, refGuardWrite{height: h - 1, id: id, sender: "alice", nonce: uint64(i + 1)})
	}

	a.SetStateRootHeight(h)
	SetRC1120RulesHeight(h + 1) // the same state and root height, the guard fold off
	withoutGuards := a.StateRoot()
	if tasks.guard.init {
		t.Fatal("the root below the height began the log")
	}
	SetEnrollmentStateRootActivationHeight(h + 1)
	withoutEnrollment := a.StateRoot()
	SetEnrollmentStateRootActivationHeight(1)
	if withoutEnrollment == withoutGuards {
		t.Fatal("the fixture has no enrollment fold")
	}
	SetRC1120RulesHeight(h)
	got := a.StateRoot()
	want := refFoldGuards(withoutGuards, refTaskGuardRoot(writes, h), emptyRecoveryRef())
	if got != want {
		t.Fatalf("root at the height %s, want the guards folded after the enrollment fold %s", got, want)
	}
	a.SetStateRootHeight(h - 1)
	below := a.StateRoot()
	SetRC1120RulesHeight(0)
	if a.StateRoot() != below {
		t.Fatal("the guards were folded below the height")
	}
}

// A store that is not wired counts as an empty one, and the guards are folded
// from the height even when both stores are empty.
func TestTaskGuards_UnwiredStoresCountAsEmpty(t *testing.T) {
	setRC1120ForTest(t, 5)
	accounts := NewAccountStore()
	accounts.Credit("alice", 1)
	bare := NewEnrollmentAwareApplier(accounts, nil)
	wired := NewEnrollmentAwareApplier(accounts, nil)
	wired.SetTaskStateStore(NewTaskStateStore())
	wired.SetRecoveryCapsuleStateStore(NewRecoveryCapsuleStateStore())
	emptyTasks := refTaskGuardRoot(nil, 0)
	for _, a := range []*EnrollmentAwareApplier{bare, wired} {
		a.SetStateRootHeight(4)
		below := a.StateRoot()
		if below != accounts.StateRoot() {
			t.Fatalf("below the height: %s", below)
		}
		a.SetStateRootHeight(5)
		if got, want := a.StateRoot(), refFoldGuards(accounts.StateRoot(), emptyTasks, emptyRecoveryRef()); got != want {
			t.Fatalf("at the height: %s, want %s", got, want)
		}
	}
}

// The root commits the guards: with the rc1120 height active, on the root a
// block publishes (EnrollmentAwareApplier.StateRoot; TaskStateStore.StateRoot
// stays as it was, the API serves it). These tests change the unexported maps
// directly, before the log begins (at the end of the
// block before the height), the only place maps can differ without a write
// (a node whose rebuilt history differs). After that every write is noted
// (TestTaskGuards_FollowerWithDifferentGuardsIsRefusedAtTheHeight covers a
// follower that differs).
func qsdmTx(id string, nonce uint64, amount float64) *mempool.Tx {
	payload := fmt.Sprintf(`{"task_id":"t1","action":"stake","amount":%g,"nonce":%d}`, amount, nonce)
	return &mempool.Tx{ID: id, Sender: "s1", ContractID: TaskContractID, Nonce: nonce, Payload: []byte(payload)}
}

func TestTaskGuards_StateRootCoversReplayGuard(t *testing.T) {
	const h = 10
	setRC1120ForTest(t, h)
	a := NewTaskStateStore()
	if err := a.ApplyHistoricalTx(qsdmTx("aaaaaaaaaaaaaaaa", 1, 1), h-1); err != nil {
		t.Fatalf("seed: %v", err)
	}
	b := a.ChainReplayClone().(*TaskStateStore)
	b.mu.Lock()
	b.senderNonce["s1"] = 999
	b.actionIDs["ffffffffffffffff"] = struct{}{}
	b.mu.Unlock()
	if blockRootAt(a, h-1) != blockRootAt(b, h-1) {
		t.Fatal("below the height the roots must not change")
	}
	if rootA, rootB := blockRootAt(a, h), blockRootAt(b, h); rootA == rootB {
		t.Errorf("block root identical (%s) after senderNonce and actionIDs changed", rootA)
	}
}

func TestTaskGuards_EqualRootImpliesEqualVerdict(t *testing.T) {
	const h = 10
	setRC1120ForTest(t, h)
	guarded := NewTaskStateStore()
	if err := guarded.ApplyHistoricalTx(qsdmTx("aaaaaaaaaaaaaaaa", 1, 1), h-1); err != nil {
		t.Fatalf("seed: %v", err)
	}
	wiped := guarded.ChainReplayClone().(*TaskStateStore)
	wiped.mu.Lock()
	wiped.senderNonce = map[string]uint64{}
	wiped.actionIDs = map[string]struct{}{}
	wiped.mu.Unlock()
	twin := guarded.ChainReplayClone().(*TaskStateStore)
	if blockRootAt(guarded, h) == blockRootAt(wiped, h) {
		t.Fatal("the guarded and the wiped store publish the same root at the height")
	}
	if blockRootAt(guarded, h) != blockRootAt(twin, h) {
		t.Fatal("two identical stores publish different roots")
	}
	cand := func() *mempool.Tx { return qsdmTx("bbbbbbbbbbbbbbbb", 1, 1) }
	errG, errT := guarded.ApplyHistoricalTx(cand(), h), twin.ApplyHistoricalTx(cand(), h)
	if (errG == nil) != (errT == nil) {
		t.Errorf("equal roots, opposite verdicts: %v / %v", errG, errT)
	}
}

// Shadow mode logs the guard bases every rc1120GuardLogEvery blocks and for
// the block before the height, as the stores stand after that block. Logging
// never begins a log, and at the height (where the root commits the guards)
// shadow mode stops.
func TestRC1120Shadow_LogsTheReplayGuardBases(t *testing.T) {
	prevEvery := rc1120GuardLogEvery
	rc1120GuardLogEvery = 3
	t.Cleanup(func() { rc1120GuardLogEvery = prevEvery })
	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })
	const h = 6
	setRC1120ForTest(t, h)
	n, tasks, recovery := newGuardNode(t)
	signers := []*guardSeedSigner{newGuardSeedSigner(t, 0xa1), newGuardSeedSigner(t, 0xb2)}
	for _, s := range signers {
		n.accounts.Credit(s.sender, 100)
	}
	n.bp.SetRC1120ShadowFrom(1)
	n.produce(t, funderHeartbeat(0))
	want := map[uint64]string{}
	for i, steps := range guardFixtureSteps() {
		var txs []*mempool.Tx
		for _, st := range steps {
			txs = append(txs, signers[st.who].tx(t, st.a))
		}
		blk := n.produce(t, txs...)
		if blk.Height%3 == 0 || blk.Height == h-1 {
			want[blk.Height] = fmt.Sprintf("tasks %s recovery %s", tasks.GuardBase(), recovery.GuardBase())
		}
		if blk.Height < h && tasks.guard.init {
			t.Fatalf("block %d: logging began the guard log", i+1)
		}
	}
	got := map[uint64]string{}
	sc := bufio.NewScanner(strings.NewReader(buf.String()))
	for sc.Scan() {
		line := sc.Text()
		i := strings.Index(line, "rc1120 shadow: replay guards after block ")
		if i < 0 {
			continue
		}
		var height uint64
		rest := line[i+len("rc1120 shadow: replay guards after block "):]
		if _, err := fmt.Sscanf(rest, "%d:", &height); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		got[height] = strings.TrimSpace(rest[strings.Index(rest, ":")+1:])
	}
	if len(got) != 2 || got[3] != want[3] || got[5] != want[5] {
		t.Fatalf("guard lines %v, want heights 3 and 5 (the block before the height) with %v", got, want)
	}
}

// At every height of the live history samples (all below the planned rc1120
// height) the block root is the one with the rules height unset.
func TestTaskGuards_LiveSampleHeightsKeepTheirRoots(t *testing.T) {
	fh, err := os.Open("testdata/issuance_live_samples.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var heights []uint64
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var b struct {
			Height uint64 `json:"height"`
		}
		if err := json.Unmarshal(sc.Bytes(), &b); err != nil {
			t.Fatal(err)
		}
		heights = append(heights, b.Height)
	}
	if len(heights) < 300 {
		t.Fatalf("%d sample heights", len(heights))
	}
	f := buildGuardFixture(t)
	aware := f.node.bp.applier.(*EnrollmentAwareApplier)
	root := func(rules, h uint64) string {
		SetRC1120RulesHeight(rules)
		defer SetRC1120RulesHeight(0)
		aware.SetStateRootHeight(h)
		return aware.StateRoot()
	}
	for _, h := range heights {
		if root(txRulesH, h) != root(0, h) {
			t.Fatalf("height %d: the root changed below the rules height", h)
		}
	}
	if root(txRulesH, txRulesH) == root(0, txRulesH) {
		t.Fatal("at the rules height the root did not commit the guards")
	}
}
