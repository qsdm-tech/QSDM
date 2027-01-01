package chain

// Tests of the i8 producer path: ProduceBlockLead, the byte budget and the
// order of pending transactions (block_budget.go). Expected counts come from
// mempool.EncodedSize, never from hard-coded sizes.

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/producerpolicy"
)

var (
	// An ML-DSA-87 signature (4,627 bytes) and public key (2,592 bytes) in
	// hex, as signed token, PULSE and wallet transactions carry them.
	i8SigHex = strings.Repeat("ab", 4627)
	i8KeyHex = strings.Repeat("cd", 2592)
	// One AddedAt for every test transaction, so transactions of one shape
	// have one encoded size.
	i8Time = time.Date(2026, 12, 4, 10, 0, 0, 123456789, time.UTC)
)

// i8BigTx is a transaction of about 14.6 KB of block JSON.
func i8BigTx(id, sender string, nonce uint64, fee float64, contract string) *mempool.Tx {
	return &mempool.Tx{ID: id, Sender: sender, Recipient: "qsdm-i8-sink", Amount: 1, Fee: fee, Nonce: nonce,
		ContractID: contract, Signature: i8SigHex, PublicKey: i8KeyHex, AddedAt: i8Time}
}

// i8SmallTx is a transaction of about 150 bytes of block JSON.
func i8SmallTx(id, sender string, nonce uint64, fee float64) *mempool.Tx {
	return &mempool.Tx{ID: id, Sender: sender, Recipient: "qsdm-i8-sink", Amount: 1, Fee: fee, Nonce: nonce, AddedAt: i8Time}
}

// i8Heartbeat is a block driver heartbeat: a zero funder self-transfer.
func i8Heartbeat(nonce uint64) *mempool.Tx {
	return &mempool.Tx{ID: fmt.Sprintf("solo-heartbeat-%d-%d", nonce, 1_790_000_000_000_000_000+nonce),
		Sender: MiningRewardFunderAddress, Recipient: MiningRewardFunderAddress, Nonce: nonce, AddedAt: i8Time}
}

// i8Span is what a pending transaction costs the budget: its bytes in block
// JSON plus a comma.
func i8Span(tx *mempool.Tx) int { return mempool.EncodedSize(tx) + 1 }

// i8Producer is a producer on a testApplier that credits funded, with a
// receipt store, MaxTxPerBlock maxTx and a pool built with poolCfg.
func i8Producer(t *testing.T, maxTx int, funded map[string]float64, poolCfg mempool.Config) (*BlockProducer, *mempool.Mempool, *ReceiptStore) {
	t.Helper()
	applier := &testApplier{balances: map[string]float64{}}
	for addr, cell := range funded {
		applier.balances[addr] = cell
	}
	pool := mempool.New(poolCfg)
	bp := NewBlockProducer(pool, applier, ProducerConfig{MaxTxPerBlock: maxTx, ProducerID: "i8-producer"})
	rs := NewReceiptStore()
	bp.SetAppendReceiptStore(rs)
	return bp, pool, rs
}

func i8Add(t *testing.T, pool *mempool.Mempool, txs ...*mempool.Tx) {
	t.Helper()
	for _, tx := range txs {
		if err := pool.Add(tx); err != nil {
			t.Fatalf("pool.Add(%s): %v", tx.ID, err)
		}
	}
}

// i8PooledBytes is the budget the non-lead transactions of blk took.
func i8PooledBytes(blk *Block, nLead int) int {
	n := 0
	for _, tx := range blk.Transactions[nLead:] {
		n += i8Span(tx)
	}
	return n
}

func i8IDs(txs []*mempool.Tx) []string {
	out := make([]string, len(txs))
	for i, tx := range txs {
		out[i] = tx.ID
	}
	return out
}

// i8Rotation is sha256(name || height as 8 big-endian bytes), computed here
// independently of senderRotation.
func i8Rotation(name string, height uint64) string {
	var h [8]byte
	binary.BigEndian.PutUint64(h[:], height)
	sum := sha256.Sum256(append([]byte(name), h[:]...))
	return string(sum[:])
}

// i8ByRotation is a copy of txs in the order of their senders' i8Rotation at
// height.
func i8ByRotation(txs []*mempool.Tx, height uint64) []*mempool.Tx {
	out := append([]*mempool.Tx(nil), txs...)
	sort.SliceStable(out, func(i, j int) bool {
		return i8Rotation(out[i].Sender, height) < i8Rotation(out[j].Sender, height)
	})
	return out
}

// i8WalletTx is a signed CELL wallet transfer of about 34.6 KB of block JSON:
// its Payload carries the signed envelope again, so
// about 7 fit BlockPoolTxBudgetBytes.
func i8WalletTx(id, sender string, nonce uint64, fee float64) *mempool.Tx {
	tx := i8BigTx(id, sender, nonce, fee, WalletTransferContractID)
	tx.Payload = make([]byte, 14_700)
	return tx
}

// i8Reward is a block driver reward: funder nonce n, paying payee.
func i8Reward(n uint64, payee string) *mempool.Tx {
	return &mempool.Tx{ID: fmt.Sprintf("solo-reward-%d-%s-0011223344556677", n, payee), Sender: MiningRewardFunderAddress,
		Recipient: payee, Amount: 0.5, Nonce: n, ContractID: MiningRewardContractID, AddedAt: i8Time}
}

// i8Plant stores, for id, a receipt of another contract (a task action), as
// one planted before i8 would be (SPEC section 7 item 2), and returns it.
func i8Plant(t *testing.T, rs *ReceiptStore, id string, status ReceiptStatus) *TxReceipt {
	t.Helper()
	rs.Store(&TxReceipt{TxID: id, ContractID: TaskContractID, BlockHeight: 1, BlockHash: "planted", Status: status})
	r, ok := rs.Get(id)
	if !ok {
		t.Fatalf("no receipt planted for %s", id)
	}
	return r
}

// The budget counts exactly the bytes a transaction adds to a block's JSON.
func TestEncodedSizeIsTheTxSpanInBlockJSON(t *testing.T) {
	a := i8SmallTx("lead-a", "alice", 0, 0)
	for _, at := range []time.Time{
		time.Now(), // local time, with a monotonic reading
		time.Date(2026, 12, 4, 18, 30, 15, 123456789, time.FixedZone("i8+0800", 8*3600)),
	} {
		tx := i8BigTx("big-<&>-tx", "sender-<&>", 3, 0.000001, QSDM20ContractID)
		tx.Payload = []byte(`{"memo":"<&>","n":1}`)
		tx.AddedAt = at
		with, err := json.Marshal(Block{Height: 7, Transactions: []*mempool.Tx{a, tx}})
		if err != nil {
			t.Fatal(err)
		}
		without, err := json.Marshal(Block{Height: 7, Transactions: []*mempool.Tx{a}})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := len(with)-len(without), mempool.EncodedSize(tx)+1; got != want {
			t.Fatalf("AddedAt %v: the tx adds %d bytes to the block, EncodedSize+1 = %d", at, got, want)
		}
		if mempool.EncodedSize(tx) < 14000 {
			t.Fatalf("a big tx is only %d bytes", mempool.EncodedSize(tx))
		}
	}
}

func TestProduceBlockLeadPutsLeadFirstAndNeverPools(t *testing.T) {
	funded := map[string]float64{}
	var paid []*mempool.Tx
	for i := 0; i < 600; i++ {
		sender := fmt.Sprintf("payer-%03d", i)
		funded[sender] = 10
		paid = append(paid, i8SmallTx(fmt.Sprintf("paid-%03d", i), sender, 0, 0.5))
	}
	bp, pool, _ := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, paid...)
	hb := i8Heartbeat(0)
	blk, err := bp.ProduceBlockLead([]*mempool.Tx{hb})
	if err != nil {
		t.Fatalf("ProduceBlockLead: %v", err)
	}
	if blk.Transactions[0].ID != hb.ID {
		t.Fatalf("first tx %s, want the heartbeat", blk.Transactions[0].ID)
	}
	if len(blk.Transactions) != 500 {
		t.Fatalf("block has %d txs, want 500 (MaxTxPerBlock, lead included)", len(blk.Transactions))
	}
	if _, ok := pool.Get(hb.ID); ok {
		t.Fatal("the heartbeat entered the pool")
	}
	if pool.Size() != 101 {
		t.Fatalf("pool size %d, want 101", pool.Size())
	}

	// A full pool refuses a fee-0 transaction, which kept the heartbeat out on
	// 89e8892. The lead never meets the pool.
	cfg := mempool.DefaultConfig()
	cfg.MaxSize = 4
	bp2, pool2, _ := i8Producer(t, 500, funded, cfg)
	for i := 0; i < 4; i++ {
		i8Add(t, pool2, i8SmallTx(fmt.Sprintf("full-%d", i), fmt.Sprintf("payer-%03d", i), 0, 0.5))
	}
	hb2 := i8Heartbeat(0)
	pool2.SetAdmissionChecker(func(tx *mempool.Tx) error {
		if tx.ID == hb2.ID {
			t.Errorf("the heartbeat reached the pool's admission checker")
		}
		return nil
	})
	if err := pool2.Add(i8SmallTx("fee-0-probe", "payer-599", 0, 0)); !errors.Is(err, mempool.ErrMempoolFull) {
		t.Fatalf("a fee-0 tx on a full pool = %v, want ErrMempoolFull", err)
	}
	blk2, err := bp2.ProduceBlockLead([]*mempool.Tx{hb2})
	if err != nil {
		t.Fatalf("ProduceBlockLead on a full pool: %v", err)
	}
	if blk2.Transactions[0].ID != hb2.ID || len(blk2.Transactions) != 5 {
		t.Fatalf("block on a full pool: %v", i8IDs(blk2.Transactions))
	}
	if pool2.Size() != 0 {
		t.Fatalf("pool size %d, want 0", pool2.Size())
	}
}

func TestProduceBlockLeadKeepsBlockBytesInBudget(t *testing.T) {
	funded := map[string]float64{}
	var big []*mempool.Tx
	for i := 0; i < 40; i++ {
		sender := fmt.Sprintf("big-sender-%02d", i)
		funded[sender] = 10
		// Signed wallet transfers: no count limit, so the bytes bind.
		big = append(big, i8BigTx(fmt.Sprintf("big-tx-%02d", i), sender, 0, 0.000001, WalletTransferContractID))
	}
	bp, pool, rs := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, big...)
	addedAt := map[*mempool.Tx]time.Time{}
	for _, tx := range big {
		addedAt[tx] = tx.AddedAt
	}
	span := i8Span(big[0])
	for _, tx := range big {
		if i8Span(tx) != span {
			t.Fatalf("test txs differ in size: %d vs %d", i8Span(tx), span)
		}
	}
	perBlock := BlockPoolTxBudgetBytes / span

	blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)})
	if err != nil {
		t.Fatalf("ProduceBlockLead: %v", err)
	}
	used := i8PooledBytes(blk, 1)
	if used > BlockPoolTxBudgetBytes {
		t.Fatalf("pooled txs take %d bytes, budget %d", used, BlockPoolTxBudgetBytes)
	}
	if used <= BlockPoolTxBudgetBytes-span {
		t.Fatalf("block not full: %d bytes used, another tx of %d would fit", used, span)
	}
	if got := len(blk.Transactions) - 1; got != perBlock {
		t.Fatalf("block carries %d big txs, want %d", got, perBlock)
	}
	inBlock := map[string]bool{}
	for _, tx := range blk.Transactions {
		inBlock[tx.ID] = true
	}
	for _, tx := range big {
		got, pending := pool.Get(tx.ID)
		_, hasReceipt := rs.Get(tx.ID)
		if inBlock[tx.ID] {
			if pending || !hasReceipt {
				t.Fatalf("%s is in the block but pending=%v receipt=%v", tx.ID, pending, hasReceipt)
			}
			continue
		}
		if !pending || got != tx || !got.AddedAt.Equal(addedAt[tx]) || hasReceipt {
			t.Fatalf("deferred %s: pending=%v same=%v receipt=%v", tx.ID, pending, got == tx, hasReceipt)
		}
	}
	// The next blocks take the rest.
	for call := 1; pool.Size() > 0; call++ {
		if call > 5 {
			t.Fatalf("pool still holds %d after %d blocks", pool.Size(), call)
		}
		blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(uint64(call))})
		if err != nil {
			t.Fatalf("block %d: %v", call, err)
		}
		if used := i8PooledBytes(blk, 1); used > BlockPoolTxBudgetBytes {
			t.Fatalf("block %d: %d bytes", call, used)
		}
	}
	for _, tx := range big {
		if r, ok := rs.Get(tx.ID); !ok || r.Status != ReceiptSuccess {
			t.Fatalf("%s: receipt %+v", tx.ID, r)
		}
	}
}

func TestProduceBlockLeadChargesNoBytesForFailures(t *testing.T) {
	funded := map[string]float64{}
	var failing, paying []*mempool.Tx
	for i := 0; i < 30; i++ {
		failing = append(failing, i8BigTx(fmt.Sprintf("broke-tx-%02d", i), fmt.Sprintf("broke-%02d", i), 0, 1.0, WalletTransferContractID))
	}
	probe := i8BigTx("paying-tx-00", "paying-00", 0, 0.001, WalletTransferContractID)
	n := BlockPoolTxBudgetBytes / i8Span(probe)
	for i := 0; i < n; i++ {
		sender := fmt.Sprintf("paying-%02d", i)
		funded[sender] = 10
		paying = append(paying, i8BigTx(fmt.Sprintf("paying-tx-%02d", i), sender, 0, 0.001, WalletTransferContractID))
	}
	bp, pool, rs := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, failing...)
	i8Add(t, pool, paying...)
	blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)})
	if err != nil {
		t.Fatalf("ProduceBlockLead: %v", err)
	}
	for _, tx := range paying {
		if !included(blk, tx.ID) {
			t.Fatalf("%s left out: the failures took budget bytes (block %v)", tx.ID, i8IDs(blk.Transactions))
		}
	}
	if used := i8PooledBytes(blk, 1); used > BlockPoolTxBudgetBytes {
		t.Fatalf("pooled txs take %d bytes", used)
	}
	for _, tx := range failing {
		r, ok := rs.Get(tx.ID)
		if !ok || r.Status != ReceiptFailed || r.IndexInBlock < len(blk.Transactions) {
			t.Fatalf("%s: receipt %+v (block has %d txs)", tx.ID, r, len(blk.Transactions))
		}
		if _, pending := pool.Get(tx.ID); pending {
			t.Fatalf("failed %s is still pending", tx.ID)
		}
	}
	if pool.Size() != 0 {
		t.Fatalf("pool size %d, want 0", pool.Size())
	}
}

// At most QSDM20MaxTxsPerBlock token txs go in a block made by
// ProduceBlockLead, although the bytes left would take another one (owner
// number TOKEN_TXS_PER_BLOCK_MAX). Failed token txs do not count, a token tx
// left out holds its sender (its next nonce, in another family, waits for
// it), and the other families still use the bytes left.
func TestProduceBlockLeadCapsTokenTxsPerBlock(t *testing.T) {
	if QSDM20MaxTxsPerBlock != 16 {
		t.Fatalf("QSDM20MaxTxsPerBlock = %d, want 16", QSDM20MaxTxsPerBlock)
	}
	funded := map[string]float64{"held": 10}
	var failing, paying, plain []*mempool.Tx
	for i := 0; i < 5; i++ {
		failing = append(failing, i8BigTx(fmt.Sprintf("doomed-token-%02d", i), fmt.Sprintf("broke-%02d", i), 0, 1.0, QSDM20ContractID))
	}
	for i := 0; i < 30; i++ {
		sender := fmt.Sprintf("minter-%02d", i)
		funded[sender] = 10
		paying = append(paying, i8BigTx(fmt.Sprintf("token-tx-%02d", i), sender, 0, 0.5, QSDM20ContractID))
	}
	for i := 0; i < 40; i++ {
		sender := fmt.Sprintf("plain-%02d", i)
		funded[sender] = 10
		plain = append(plain, i8SmallTx(fmt.Sprintf("plain-tx-%02d", i), sender, 0, 0.5))
	}
	// held's token tx comes after the cap is reached; its next nonce, a
	// plain transfer, comes later still.
	heldToken := i8BigTx("held-token-n3", "held", 3, 0.1, QSDM20ContractID)
	heldNext := i8SmallTx("held-plain-n4", "held", 4, 0.01)
	bp, pool, rs := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, failing...)
	i8Add(t, pool, paying...)
	i8Add(t, pool, heldToken)
	i8Add(t, pool, plain...)
	i8Add(t, pool, heldNext)

	blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)})
	if err != nil {
		t.Fatalf("ProduceBlockLead: %v", err)
	}
	tokens := 0
	for _, tx := range blk.Transactions {
		if tx.ContractID == QSDM20ContractID {
			tokens++
		}
	}
	if tokens != QSDM20MaxTxsPerBlock {
		t.Fatalf("block carries %d token txs, want %d", tokens, QSDM20MaxTxsPerBlock)
	}
	// Token txs of equal fee go in arrival order: with equal AddedAt, the
	// order the pool admitted them.
	byTurn := paying
	firstIn := map[*mempool.Tx]bool{}
	for _, tx := range paying[:QSDM20MaxTxsPerBlock] {
		firstIn[tx] = true
	}
	same := 0
	for _, tx := range i8ByRotation(paying, blk.Height)[:QSDM20MaxTxsPerBlock] {
		if firstIn[tx] {
			same++
		}
	}
	if same == QSDM20MaxTxsPerBlock {
		t.Fatal("setup: sender rotation would pick the same token txs as arrival order")
	}
	for i, tx := range byTurn {
		if (i < QSDM20MaxTxsPerBlock) != included(blk, tx.ID) {
			t.Fatalf("%s included=%v; want the first %d by fee, then arrival", tx.ID, included(blk, tx.ID), QSDM20MaxTxsPerBlock)
		}
	}
	rest := byTurn[QSDM20MaxTxsPerBlock:]
	if used := i8PooledBytes(blk, 1); used+i8Span(rest[0]) > BlockPoolTxBudgetBytes {
		t.Fatalf("setup: %d bytes used, so the bytes, not the count, stopped the next token tx", used)
	}
	for _, tx := range failing {
		r, ok := rs.Get(tx.ID)
		if !ok || r.Status != ReceiptFailed {
			t.Fatalf("%s: receipt %+v", tx.ID, r)
		}
		if _, pending := pool.Get(tx.ID); pending {
			t.Fatalf("failed %s is still pending", tx.ID)
		}
	}
	for _, tx := range plain {
		if !included(blk, tx.ID) {
			t.Fatalf("plain %s left out after the token cap", tx.ID)
		}
	}
	for _, tx := range append(append([]*mempool.Tx(nil), rest...), heldToken, heldNext) {
		_, hasReceipt := rs.Get(tx.ID)
		got, pending := pool.Get(tx.ID)
		if included(blk, tx.ID) || hasReceipt || !pending || got != tx {
			t.Fatalf("%s: included=%v receipt=%v pending=%v; want it untried and pending", tx.ID, included(blk, tx.ID), hasReceipt, pending)
		}
	}

	// The next block takes the remaining token txs (fewer than the cap) and
	// held's two, in nonce order.
	blk, err = bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(1)})
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]int{}
	for i, tx := range blk.Transactions {
		pos[tx.ID] = i
	}
	for _, tx := range append(append([]*mempool.Tx(nil), rest...), heldToken, heldNext) {
		if _, ok := pos[tx.ID]; !ok {
			t.Fatalf("second block left out %s: %v", tx.ID, i8IDs(blk.Transactions))
		}
	}
	if pos[heldToken.ID] > pos[heldNext.ID] {
		t.Fatalf("held's nonce 4 at %d before its nonce 3 at %d", pos[heldNext.ID], pos[heldToken.ID])
	}
	if pool.Size() != 0 {
		t.Fatalf("pool size %d, want 0", pool.Size())
	}
}

func TestProduceBlockLeadSealsThroughAFailingFlood(t *testing.T) {
	var flood []*mempool.Tx
	for i := 0; i < 600; i++ {
		flood = append(flood, i8SmallTx(fmt.Sprintf("doomed-%03d", i), fmt.Sprintf("broke-%03d", i), 0, 1.0))
	}
	bp, pool, rs := i8Producer(t, 500, nil, mempool.DefaultConfig())
	i8Add(t, pool, flood...)
	failed := func() int {
		n := 0
		for _, tx := range flood {
			if r, ok := rs.Get(tx.ID); ok && r.Status == ReceiptFailed {
				n++
			}
		}
		return n
	}
	for call, want := range []struct{ failed, pending int }{{499, 101}, {600, 0}} {
		hb := i8Heartbeat(uint64(call))
		blk, err := bp.ProduceBlockLead([]*mempool.Tx{hb})
		if err != nil {
			t.Fatalf("call %d: %v (a failing flood must not stop the seal)", call+1, err)
		}
		if len(blk.Transactions) != 1 || blk.Transactions[0].ID != hb.ID {
			t.Fatalf("call %d: block %v, want the heartbeat only", call+1, i8IDs(blk.Transactions))
		}
		if got := failed(); got != want.failed {
			t.Fatalf("call %d: %d TxFailed receipts, want %d", call+1, got, want.failed)
		}
		if pool.Size() != want.pending {
			t.Fatalf("call %d: pool size %d, want %d", call+1, pool.Size(), want.pending)
		}
	}
}

func TestProduceBlockLeadHoldsSenderAfterDeferral(t *testing.T) {
	funded := map[string]float64{"held": 10, "other": 10}
	filler := i8BigTx("filler-00", "filler-00", 0, 2, "")
	k := BlockPoolTxBudgetBytes / i8Span(filler)
	var fillers []*mempool.Tx
	for i := 0; i < k; i++ {
		sender := fmt.Sprintf("filler-%02d", i)
		funded[sender] = 10
		fillers = append(fillers, i8BigTx(fmt.Sprintf("filler-%02d", i), sender, 0, 2, ""))
	}
	heldBig := i8BigTx("held-n5-big", "held", 5, 1, "")
	heldSmall := i8SmallTx("held-n6-small", "held", 6, 1)
	other := i8SmallTx("other-small", "other", 0, 0.5)
	left := BlockPoolTxBudgetBytes - k*i8Span(filler)
	if i8Span(heldBig) <= left || i8Span(heldSmall) > left || i8Span(other) > left {
		t.Fatalf("setup: %d bytes left after the fillers; held big %d, held small %d, other %d",
			left, i8Span(heldBig), i8Span(heldSmall), i8Span(other))
	}
	bp, pool, rs := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, fillers...)
	i8Add(t, pool, heldBig, heldSmall, other)
	blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)})
	if err != nil {
		t.Fatalf("ProduceBlockLead: %v", err)
	}
	for _, tx := range fillers {
		if !included(blk, tx.ID) {
			t.Fatalf("filler %s left out", tx.ID)
		}
	}
	// held's nonce 5 does not fit, so its nonce 6 is not tried either, even
	// though it would fit; another sender's small tx is.
	for _, tx := range []*mempool.Tx{heldBig, heldSmall} {
		if included(blk, tx.ID) {
			t.Fatalf("%s was included", tx.ID)
		}
		if _, ok := rs.Get(tx.ID); ok {
			t.Fatalf("%s was tried: it has a receipt", tx.ID)
		}
		if got, ok := pool.Get(tx.ID); !ok || got != tx {
			t.Fatalf("%s is no longer pending", tx.ID)
		}
	}
	if !included(blk, other.ID) {
		t.Fatalf("the other sender's small tx was left out: %v", i8IDs(blk.Transactions))
	}
	// The next block takes both, in nonce order.
	blk, err = bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(1)})
	if err != nil {
		t.Fatal(err)
	}
	got := i8IDs(blk.Transactions)
	if len(got) != 3 || got[1] != heldBig.ID || got[2] != heldSmall.ID {
		t.Fatalf("second block %v, want the heartbeat then held's nonces 5 and 6", got)
	}
}

func TestProduceBlockLeadLeavesOversizeTxPooled(t *testing.T) {
	funded := map[string]float64{"whale": 10, "small-a": 10, "small-b": 10, "small-c": 10}
	whale := i8SmallTx("whale-tx", "whale", 0, 5)
	whale.Payload = make([]byte, 300*1024)
	if i8Span(whale) <= BlockPoolTxBudgetBytes {
		t.Fatalf("setup: the oversize tx is only %d bytes", i8Span(whale))
	}
	smalls := []*mempool.Tx{
		i8SmallTx("small-tx-a", "small-a", 0, 0.1),
		i8SmallTx("small-tx-b", "small-b", 0, 0.1),
		i8SmallTx("small-tx-c", "small-c", 0, 0.1),
	}
	bp, pool, rs := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, whale)
	i8Add(t, pool, smalls...)
	for call := 0; call < 2; call++ {
		hb := i8Heartbeat(uint64(call))
		blk, err := bp.ProduceBlockLead([]*mempool.Tx{hb})
		if err != nil {
			t.Fatalf("call %d: %v", call+1, err)
		}
		if blk.Transactions[0].ID != hb.ID || included(blk, whale.ID) {
			t.Fatalf("call %d: block %v", call+1, i8IDs(blk.Transactions))
		}
		if call == 0 && len(blk.Transactions) != 4 {
			t.Fatalf("first block %v, want the heartbeat and the three small txs", i8IDs(blk.Transactions))
		}
		if got, ok := pool.Get(whale.ID); !ok || got != whale {
			t.Fatalf("call %d: the oversize tx left the pool", call+1)
		}
		if _, ok := rs.Get(whale.ID); ok {
			t.Fatalf("call %d: the oversize tx was tried", call+1)
		}
	}
}

func TestProduceBlockLeadCutsLeadToMaxTx(t *testing.T) {
	bp, pool, rs := i8Producer(t, 2, map[string]float64{MiningRewardFunderAddress: 100, "payer": 10}, mempool.DefaultConfig())
	pooled := i8SmallTx("pooled-tx", "payer", 0, 1)
	i8Add(t, pool, pooled)
	var lead []*mempool.Tx
	for n := uint64(7); n < 10; n++ {
		lead = append(lead, &mempool.Tx{ID: fmt.Sprintf("solo-reward-%d-miner-x-0011223344556677", n), Sender: MiningRewardFunderAddress,
			Recipient: "miner-x", Amount: 0.5, Nonce: n, ContractID: MiningRewardContractID, AddedAt: i8Time})
	}
	blk, err := bp.ProduceBlockLead(lead)
	if err != nil {
		t.Fatalf("ProduceBlockLead: %v", err)
	}
	if got := i8IDs(blk.Transactions); len(got) != 2 || got[0] != lead[0].ID || got[1] != lead[1].ID {
		t.Fatalf("block %v, want the first two lead txs in order", got)
	}
	for i, tx := range lead {
		r, ok := rs.Get(tx.ID)
		if i < 2 && (!ok || r.Status != ReceiptSuccess || r.IndexInBlock != i) {
			t.Fatalf("lead %d: receipt %+v", i, r)
		}
		if i == 2 && ok {
			t.Fatal("the third lead tx was tried")
		}
	}
	if _, ok := rs.Get(pooled.ID); ok {
		t.Fatal("a pooled tx was tried with no attempts left")
	}
	if got, ok := pool.Get(pooled.ID); !ok || got != pooled {
		t.Fatal("the pooled tx left the pool")
	}
}

// i8FailingSigner fails every signature, so ProduceBlockLead fails after it
// applied the block.
type i8FailingSigner struct{}

func (i8FailingSigner) Sign([]byte) ([]byte, error) { return nil, errors.New("hsm unavailable") }
func (i8FailingSigner) GetPublicKey() []byte        { return []byte("i8-test-public-key") }

func TestProduceBlockLeadErrorLeavesPoolAsItWas(t *testing.T) {
	funded := map[string]float64{"payer-a": 10, "payer-b": 10, "payer-c": 10}
	bp, pool, rs := i8Producer(t, 500, funded, mempool.DefaultConfig())
	committed := i8SmallTx("already-committed", "payer-c", 0, 0.1)
	rs.Store(&TxReceipt{TxID: committed.ID, BlockHeight: 1, Status: ReceiptSuccess})
	i8Add(t, pool,
		i8SmallTx("ok-a", "payer-a", 0, 0.1),
		i8BigTx("ok-b", "payer-b", 0, 0.2, QSDM20ContractID),
		i8SmallTx("doomed", "broke", 0, 0.3),
		committed,
	)
	before := map[*mempool.Tx]bool{}
	for _, c := range pool.Pending() {
		if c.Tx != committed {
			before[c.Tx] = true
		}
	}
	bp.SetBlockSigner(i8FailingSigner{})
	hb := i8Heartbeat(0)
	if _, err := bp.ProduceBlockLead([]*mempool.Tx{hb}); err == nil || !strings.Contains(err.Error(), "hsm unavailable") {
		t.Fatalf("ProduceBlockLead with a failing signer = %v", err)
	}
	after := pool.Pending()
	if len(after) != len(before) {
		t.Fatalf("pool holds %d, want %d", len(after), len(before))
	}
	for _, c := range after {
		if !before[c.Tx] {
			t.Fatalf("%s is pending but was not before", c.Tx.ID)
		}
	}
	if _, ok := pool.Get(hb.ID); ok {
		t.Fatal("the lead entered the pool")
	}
	if _, ok := pool.Get(committed.ID); ok {
		t.Fatal("a tx whose ID a receipt owns is still pending")
	}
	if rs.Count() != 1 || bp.HasTip() {
		t.Fatalf("receipts %d, tip %v after a failed seal", rs.Count(), bp.HasTip())
	}
}

func TestOrderBlockCandidatesFamiliesTakeTurns(t *testing.T) {
	funded := map[string]float64{}
	var tokens, fee0 []*mempool.Tx
	tokenFee := DustToCell(101)
	for i := 0; i < 60; i++ {
		sender := fmt.Sprintf("minter-%02d", i)
		funded[sender] = 10
		tokens = append(tokens, i8BigTx(fmt.Sprintf("token-tx-%02d", i), sender, 0, tokenFee, QSDM20ContractID))
	}
	for i := 0; i < 3; i++ {
		sender := fmt.Sprintf("pulse-%d", i)
		funded[sender] = 10
		fee0 = append(fee0, i8BigTx(fmt.Sprintf("pulse-tx-%d", i), sender, 0, 0, PulseContractID))
	}
	for i := 0; i < 2; i++ {
		sender := fmt.Sprintf("worker-%d", i)
		funded[sender] = 10
		fee0 = append(fee0, i8BigTx(fmt.Sprintf("task-tx-%d", i), sender, 0, 0, TaskContractID))
	}
	bp, pool, _ := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, tokens...)
	i8Add(t, pool, fee0...)
	blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tx := range fee0 {
		if !included(blk, tx.ID) {
			t.Fatalf("fee-0 %s left out by fee-paying token txs: %v", tx.ID, i8IDs(blk.Transactions))
		}
	}
	tokenBytes := 0
	for _, tx := range blk.Transactions[1:] {
		if tx.ContractID == QSDM20ContractID {
			tokenBytes += i8Span(tx)
		}
	}
	if tokenBytes == 0 || tokenBytes > BlockPoolTxBudgetBytes || i8PooledBytes(blk, 1) > BlockPoolTxBudgetBytes {
		t.Fatalf("token bytes %d, pooled bytes %d", tokenBytes, i8PooledBytes(blk, 1))
	}
	if n := len(blk.Transactions) - 1 - len(fee0); n > QSDM20MaxTxsPerBlock {
		t.Fatalf("%d token txs in one block", n)
	}
	// Plain fee order would have put the QSDM20MaxTxsPerBlock token txs the
	// block may carry first (they all pay more), and left bytes for fewer
	// than the five fee-0 txs.
	if left := BlockPoolTxBudgetBytes - QSDM20MaxTxsPerBlock*i8Span(tokens[0]); left/i8Span(fee0[0]) >= len(fee0) {
		t.Fatalf("setup: %d bytes left after the token txs hold every fee-0 tx", left)
	}

	// Unit: two families of one tx each; the first alternates with height.
	cands := []mempool.Candidate{
		{Tx: i8SmallTx("t-token", "a", 0, 1), Size: 10, Seq: 1},
		{Tx: i8SmallTx("t-pulse", "b", 0, 0), Size: 10, Seq: 2},
	}
	cands[0].Tx.ContractID, cands[1].Tx.ContractID = QSDM20ContractID, PulseContractID
	for height, first := range map[uint64]string{0: "t-pulse", 1: "t-token", 2: "t-pulse", 7: "t-token"} {
		out, sizes := orderBlockCandidates(append([]mempool.Candidate(nil), cands...), height)
		if len(out) != 2 || out[0].ID != first || sizes[out[0]] != 10 {
			t.Fatalf("height %d: order %v, want %s first", height, i8IDs(out), first)
		}
	}
}

// Inside a family (review findings on the task-action flood and on fee-first
// order): the lane at the family's fee floor (0, or QSDM20MinFeeDust for a
// token transaction) and the lane above it take turns, the starting lane
// rotating with height. Inside a lane each round takes the lowest nonce of
// every sender; the paying lane puts the higher fee first; then senders go in
// sha256(sender || height) order, never in arrival order, except in
// qsdm/token/v1, which goes in arrival order.
func TestOrderBlockCandidatesLanesAndSenderTurns(t *testing.T) {
	at := func(sec int) time.Time { return i8Time.Add(time.Duration(sec) * time.Second) }
	mk := func(id, sender string, nonce uint64, fee float64, contract string, sec int) *mempool.Tx {
		tx := i8SmallTx(id, sender, nonce, fee)
		tx.ContractID, tx.AddedAt = contract, at(sec)
		return tx
	}
	// Candidates in the order given (Seq), each with its own size.
	cands := func(txs ...*mempool.Tx) []mempool.Candidate {
		out := make([]mempool.Candidate, len(txs))
		for i, tx := range txs {
			out[i] = mempool.Candidate{Tx: tx, Size: 100 + i, Seq: uint64(i + 1)}
		}
		return out
	}
	check := func(what string, cs []mempool.Candidate, height uint64, want []string) {
		t.Helper()
		out, sizes := orderBlockCandidates(append([]mempool.Candidate(nil), cs...), height)
		if got := i8IDs(out); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("%s, height %d: order %v, want %v", what, height, got, want)
		}
		for _, c := range cs {
			if sizes[c.Tx] != c.Size {
				t.Fatalf("%s: size of %s %d, want %d", what, c.Tx.ID, sizes[c.Tx], c.Size)
			}
		}
	}

	// One sender's backlog takes one place per round. The flooder's actions
	// (fee 0, the first to arrive, out of nonce order) come one per round in
	// nonce order; every other sender's action is in round 0, in rotation
	// order whenever it arrived.
	flood := []*mempool.Tx{
		mk("flood-n7", "flooder", 7, 0, TaskContractID, 0),
		mk("flood-n5", "flooder", 5, 0, TaskContractID, 1),
		mk("flood-n6", "flooder", 6, 0, TaskContractID, 2),
	}
	workers := []*mempool.Tx{
		mk("worker-late", "worker-late", 0, 0, TaskContractID, 9),
		mk("worker-mid", "worker-mid", 3, 0, TaskContractID, 5),
		mk("worker-early", "worker-early", 1, 0, TaskContractID, 3),
	}
	firsts := map[string]bool{}
	for height := uint64(0); height < 12; height++ {
		round0 := i8ByRotation(append([]*mempool.Tx{flood[1]}, workers...), height)
		check("task flood", cands(append(append([]*mempool.Tx(nil), flood...), workers...)...), height,
			append(i8IDs(round0), "flood-n6", "flood-n7"))
		firsts[round0[0].Sender] = true
	}
	if len(firsts) < 2 {
		t.Fatalf("the same sender went first at every height: %v", firsts)
	}

	// The paying lane: the higher fee first, then rotation, not arrival.
	pay := []*mempool.Tx{
		mk("pay-first-in", "payer-a", 0, 1, WalletTransferContractID, 0),
		mk("pay-rich", "payer-rich", 0, 9, WalletTransferContractID, 5),
		mk("pay-second-in", "payer-b", 0, 1, WalletTransferContractID, 1),
		mk("pay-third-in", "payer-c", 0, 1, WalletTransferContractID, 2),
	}
	for height := uint64(0); height < 6; height++ {
		check("paying lane", cands(pay...), height,
			append([]string{"pay-rich"}, i8IDs(i8ByRotation([]*mempool.Tx{pay[0], pay[2], pay[3]}, height))...))
	}

	// Lanes: fee-0 transfers (Hive sends) and fee-paying ones take turns in
	// their family, the fee-0 lane first at even heights.
	hive := []*mempool.Tx{
		mk("hive-1", "hive-1", 0, 0, WalletTransferContractID, 8),
		mk("hive-2", "hive-2", 0, 0, WalletTransferContractID, 9),
	}
	dust := []*mempool.Tx{
		mk("dust-2", "dust-2", 0, DustToCell(2), WalletTransferContractID, 0),
		mk("dust-1", "dust-1", 0, DustToCell(1), WalletTransferContractID, 1),
		mk("dust-1b", "dust-1b", 0, DustToCell(1), WalletTransferContractID, 2),
	}
	for height := uint64(0); height < 6; height++ {
		zero := i8IDs(i8ByRotation(hive, height))
		paid := append([]string{"dust-2"}, i8IDs(i8ByRotation(dust[1:], height))...)
		want := []string{zero[0], paid[0], zero[1], paid[1], paid[2]}
		if height%2 == 1 {
			want = []string{paid[0], zero[0], paid[1], zero[1], paid[2]}
		}
		check("wallet lanes", cands(append(append([]*mempool.Tx(nil), dust...), hive...)...), height, want)
	}

	// A token transaction at the token fee floor (the fee Blackbeard drafts
	// carry) is in the floor lane; 101 dust is above it. Inside each lane the
	// token family goes in arrival order: the higher fee
	// first in the paying lane, then the earlier AddedAt, then the earlier
	// admission. Only the lane that starts changes with height.
	tokens := []*mempool.Tx{
		mk("tok-101-late", "tok-a", 0, DustToCell(101), QSDM20ContractID, 7),
		mk("tok-101-early", "tok-b", 0, DustToCell(101), QSDM20ContractID, 1),
		mk("tok-101-tie-1", "tok-c", 0, DustToCell(101), QSDM20ContractID, 4),
		mk("tok-floor-late", "tok-d", 0, DustToCell(QSDM20MinFeeDust), QSDM20ContractID, 6),
		mk("tok-101-tie-2", "tok-e", 0, DustToCell(101), QSDM20ContractID, 4),
		mk("tok-102", "tok-f", 0, DustToCell(102), QSDM20ContractID, 9),
		mk("tok-floor-early", "tok-g", 0, DustToCell(QSDM20MinFeeDust), QSDM20ContractID, 2),
	}
	if feeFloorCell(QSDM20ContractID) != tokens[3].Fee || feeFloorCell(WalletTransferContractID) != 0 {
		t.Fatalf("fee floors: token %v, wallet %v", feeFloorCell(QSDM20ContractID), feeFloorCell(WalletTransferContractID))
	}
	floor := []string{"tok-floor-early", "tok-floor-late"}
	paid := []string{"tok-102", "tok-101-early", "tok-101-tie-1", "tok-101-tie-2", "tok-101-late"}
	equal101 := []*mempool.Tx{tokens[1], tokens[2], tokens[4], tokens[0]} // in arrival order
	rotationDiffers := false
	for height := uint64(0); height < 12; height++ {
		want := []string{floor[0], paid[0], floor[1], paid[1], paid[2], paid[3], paid[4]}
		if height%2 == 1 {
			want = []string{paid[0], floor[0], paid[1], floor[1], paid[2], paid[3], paid[4]}
		}
		check("token lanes", cands(tokens...), height, want)
		if strings.Join(i8IDs(i8ByRotation(equal101, height)), " ") != strings.Join(i8IDs(equal101), " ") {
			rotationDiffers = true
		}
	}
	if !rotationDiffers {
		t.Fatal("setup: sender rotation gives arrival order at every height")
	}

	// A transaction without a sender is a sender of its own, keyed by its ID.
	loners := []*mempool.Tx{mk("loner-a", "", 0, 0, "", 0), mk("loner-b", "", 0, 0, "", 1)}
	for height := uint64(0); height < 4; height++ {
		want := []string{"loner-a", "loner-b"}
		if i8Rotation("loner-b", height) < i8Rotation("loner-a", height) {
			want = []string{"loner-b", "loner-a"}
		}
		check("no sender", cands(loners...), height, want)
	}

	if out, sizes := orderBlockCandidates(nil, 3); len(out) != 0 || len(sizes) != 0 {
		t.Fatal("candidates from nothing")
	}
}

// Review finding (free task-action flood): one account queues 2,000 task
// actions that all apply (fee 0, as the task rules require, so one family and
// one lane) at contiguous nonces. Another sender's action, added after them,
// is in the next block anyway, at every height: senders take turns inside a
// lane, so one account cannot hold its family's share of the budget. On
// a00b696 the family was first come, first served, about 17 task actions fit
// a block, and the other action waited about 117 blocks.
func TestProduceBlockLeadTaskFloodLetsAnotherSenderIn(t *testing.T) {
	const flood = 2000
	task := func(id, sender string, nonce uint64) *mempool.Tx {
		tx := i8BigTx(id, sender, nonce, 0, TaskContractID)
		tx.Amount = 0 // a 'stop' moves nothing and is charged nothing
		return tx
	}
	bp, pool, rs := i8Producer(t, 500, nil, mempool.DefaultConfig())
	for n := uint64(0); n < flood; n++ {
		i8Add(t, pool, task(fmt.Sprintf("stop-%04d", n), "flooder", n))
	}
	if perBlock := BlockPoolTxBudgetBytes / i8Span(task("stop-0000", "flooder", 0)); perBlock < 2 || 3*perBlock >= flood {
		t.Fatalf("setup: %d task actions per block", perBlock)
	}
	next := uint64(0) // the flooder's lowest pending nonce
	for call := uint64(0); call < 3; call++ {
		honest := task(fmt.Sprintf("honest-%d", call), fmt.Sprintf("worker-%d", call), 0)
		i8Add(t, pool, honest)
		blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(call)})
		if err != nil {
			t.Fatalf("block %d: %v", call, err)
		}
		if r, ok := rs.Get(honest.ID); !included(blk, honest.ID) || !ok || r.Status != ReceiptSuccess {
			t.Fatalf("block %d: %s, added after %d actions of one sender, was left out", blk.Height, honest.ID, flood-int(next))
		}
		// The rest of the block is the flooder's, in nonce order, up to the
		// budget.
		for _, tx := range blk.Transactions[1:] {
			if tx.Sender != "flooder" {
				continue
			}
			if tx.Nonce != next {
				t.Fatalf("block %d: the flooder's nonce %d, want %d", blk.Height, tx.Nonce, next)
			}
			next++
		}
		after, ok := pool.Get(fmt.Sprintf("stop-%04d", next))
		if used := i8PooledBytes(blk, 1); !ok || used > BlockPoolTxBudgetBytes || used+i8Span(after) <= BlockPoolTxBudgetBytes {
			t.Fatalf("block %d: %d pooled bytes; the flooder's next action pending=%v: want a full budget", blk.Height, used, ok)
		}
	}
	if pool.Size() != flood-int(next) {
		t.Fatalf("pool %d, want the flooder's %d left", pool.Size(), flood-int(next))
	}
}

// Review finding (fee-first order inside a family): about 7 signed wallet
// transfers fit the budget, and one paying 1 dust went ahead of every fee-0
// one, so perBlock+1 of them kept every Hive CELL send (fee 0) out of every
// block until it expired. The fee-0 lane now takes turns with the paying
// lane, so the Hive send is in the first block, whichever lane starts. The
// same holds for a token transaction at the token fee floor (the fee of a
// Blackbeard draft) against more 101-dust token transactions than a block
// takes (QSDM20MaxTxsPerBlock).
func TestProduceBlockLeadFeeFloorLaneTakesTurns(t *testing.T) {
	cases := []struct {
		name   string
		paying func(i int) *mempool.Tx // one block takes fewer than len+1 of them
		floor  func() *mempool.Tx      // added last
		max    int                     // per block, or 0: the bytes decide
		count  int                     // paying txs
	}{
		{name: "fee-0 wallet transfer",
			paying: func(i int) *mempool.Tx {
				return i8WalletTx(fmt.Sprintf("dust-%02d", i), fmt.Sprintf("dust-%02d", i), 0, DustToCell(1))
			},
			floor: func() *mempool.Tx { return i8WalletTx("hive-send", "hive-user", 0, 0) },
			count: BlockPoolTxBudgetBytes/i8Span(i8WalletTx("dust-00", "dust-00", 0, DustToCell(1))) + 1},
		{name: "floor-fee token tx",
			paying: func(i int) *mempool.Tx {
				return i8BigTx(fmt.Sprintf("tok-%02d", i), fmt.Sprintf("tok-%02d", i), 0, DustToCell(101), QSDM20ContractID)
			},
			floor: func() *mempool.Tx {
				return i8BigTx("blackbeard", "bb-user", 0, DustToCell(QSDM20MinFeeDust), QSDM20ContractID)
			},
			max: QSDM20MaxTxsPerBlock, count: QSDM20MaxTxsPerBlock + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			span := i8Span(tc.paying(0))
			perBlock := BlockPoolTxBudgetBytes / span
			if tc.max > 0 && tc.max < perBlock {
				perBlock = tc.max
			}
			if tc.count <= perBlock || BlockPoolTxBudgetBytes/i8Span(tc.floor()) < perBlock {
				t.Fatalf("setup: %d paying txs, %d per block", tc.count, perBlock)
			}
			for pre := uint64(0); pre < 2; pre++ { // each lane starts once
				funded := map[string]float64{tc.floor().Sender: 10}
				var paying []*mempool.Tx
				for i := 0; i < tc.count; i++ {
					tx := tc.paying(i)
					funded[tx.Sender] = 10
					paying = append(paying, tx)
				}
				bp, pool, _ := i8Producer(t, 500, funded, mempool.DefaultConfig())
				for n := uint64(0); n < pre; n++ {
					if _, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(n)}); err != nil {
						t.Fatal(err)
					}
				}
				floor := tc.floor()
				i8Add(t, pool, paying...)
				i8Add(t, pool, floor)
				blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(pre)})
				if err != nil {
					t.Fatalf("height %d: %v", pre, err)
				}
				if !included(blk, floor.ID) {
					t.Fatalf("height %d: %s (fee %v) left out by %d txs paying more: %v", blk.Height, floor.ID, floor.Fee, tc.count, i8IDs(blk.Transactions))
				}
				if n := len(blk.Transactions) - 1; n != perBlock {
					t.Fatalf("height %d: %d pooled txs in the block, want %d", blk.Height, n, perBlock)
				}
				if pool.Size() != tc.count+1-perBlock {
					t.Fatalf("height %d: pool %d, want %d", blk.Height, pool.Size(), tc.count+1-perBlock)
				}
			}
		})
	}
}

// Sender rotation in the token family: a token sender never
// has more than one token tx pending, so rotation only drew a fresh random
// order every block; with the queue held full some txs waited past the
// mempool's 30-minute eviction (about 180 blocks) and left with no receipt.
// In arrival order, with the queue held at the token route's 960 for 240
// blocks, QSDM20MaxTxsPerBlock token txs go in every block and every
// admitted one is in one of the 60 blocks after its admission. With a
// 101-dust sender keeping 16 in the paying lane (lanes take turns: 8 a
// block each), every floor-fee one is in one of the next 118 blocks.
func TestProduceBlockLeadTokenQueueServedInArrivalOrder(t *testing.T) {
	const queue = 960 // api.QSDM20MaxPendingTxs (pkg/api imports this package)
	const blocks = 240
	cases := []struct {
		name    string
		paying  int // token txs at 101 dust kept pending; the rest pay the floor
		maxWait int // blocks from admission to inclusion, floor-fee txs
	}{
		{name: "floor fee only", maxWait: queue / QSDM20MaxTxsPerBlock},
		{name: "16 at 101 dust", paying: QSDM20MaxTxsPerBlock, maxWait: (queue - QSDM20MaxTxsPerBlock) / (QSDM20MaxTxsPerBlock / 2)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			applier := &testApplier{balances: map[string]float64{}}
			pool := mempool.New(mempool.DefaultConfig())
			bp := NewBlockProducer(pool, applier, ProducerConfig{MaxTxPerBlock: 500, ProducerID: "i8-producer"})
			bp.SetAppendReceiptStore(NewReceiptStore())
			type waiting struct {
				added uint64 // the block before which it was admitted
				floor bool
			}
			pending := map[string]waiting{}
			nonce := map[string]uint64{}
			var free []string // senders with no token tx pending
			payingPending := 0
			add := func(b uint64, feeDust uint64) {
				var s string
				if n := len(free); n > 0 {
					s, free = free[n-1], free[:n-1]
				} else {
					s = fmt.Sprintf("tok-sender-%04d", len(nonce))
					applier.balances[s] = 1
				}
				tx := i8SmallTx(fmt.Sprintf("tok-%s-n%d", s, nonce[s]), s, nonce[s], DustToCell(feeDust))
				tx.ContractID, tx.Amount, tx.AddedAt = QSDM20ContractID, 0, i8Time.Add(time.Duration(b)*10*time.Second)
				nonce[s]++
				i8Add(t, pool, tx)
				pending[tx.ID] = waiting{added: b, floor: feeDust == QSDM20MinFeeDust}
				if feeDust != QSDM20MinFeeDust {
					payingPending++
				}
			}
			worst, served := 0, 0
			for b := uint64(0); b < blocks; b++ {
				for payingPending < tc.paying {
					add(b, 101)
				}
				for len(pending) < queue {
					add(b, QSDM20MinFeeDust)
				}
				blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(b)})
				if err != nil {
					t.Fatalf("block %d: %v", b, err)
				}
				if n := len(blk.Transactions) - 1; n != QSDM20MaxTxsPerBlock {
					t.Fatalf("block %d: %d token txs, want %d", b, n, QSDM20MaxTxsPerBlock)
				}
				for _, tx := range blk.Transactions[1:] {
					w, ok := pending[tx.ID]
					if !ok {
						t.Fatalf("block %d: %s was not pending", b, tx.ID)
					}
					delete(pending, tx.ID)
					free = append(free, tx.Sender)
					if !w.floor {
						payingPending--
						continue
					}
					served++
					if wait := int(b-w.added) + 1; wait > worst {
						worst = wait
					}
				}
			}
			if worst > tc.maxWait || worst > 180 {
				t.Fatalf("a floor-fee token tx waited %d blocks, want at most %d", worst, tc.maxWait)
			}
			// Nothing still pending has been passed over for that long either.
			for id, w := range pending {
				if w.floor && int(blocks-w.added) >= tc.maxWait {
					t.Fatalf("%s pending since block %d, %d blocks", id, w.added, blocks-w.added)
				}
			}
			if served == 0 || pool.Size() != len(pending) {
				t.Fatalf("served %d floor-fee txs, pool %d, pending %d", served, pool.Size(), len(pending))
			}
			t.Logf("%d floor-fee token txs served, longest wait %d blocks", served, worst)
		})
	}
}

// Review finding (lead receipt collisions untested): a lead transaction whose
// ID a receipt of another contract already owns is dropped, as ProduceBlock
// drops a pooled one. The receipt stays as it was, the drop is counted, the
// dropped transaction never enters the pool, and the rest of the lead and the
// pool still go in.
func TestProduceBlockLeadDropsLeadTxWhoseIDAReceiptOwns(t *testing.T) {
	for _, status := range []ReceiptStatus{ReceiptSuccess, ReceiptFailed} {
		t.Run(fmt.Sprintf("status %d", status), func(t *testing.T) {
			bp, pool, rs := i8Producer(t, 500, map[string]float64{MiningRewardFunderAddress: 100, "payer": 10}, mempool.DefaultConfig())
			lead0, lead1 := i8Reward(7, "miner-a"), i8Reward(8, "miner-b")
			planted := i8Plant(t, rs, lead0.ID, status)
			pooled := i8SmallTx("pooled-tx", "payer", 0, 1)
			i8Add(t, pool, pooled)
			before := TxIDUniqueStats().ProductionSkipped
			blk, err := bp.ProduceBlockLead([]*mempool.Tx{lead0, lead1})
			if err != nil {
				t.Fatalf("ProduceBlockLead: %v", err)
			}
			if got := i8IDs(blk.Transactions); len(got) != 2 || got[0] != lead1.ID || got[1] != pooled.ID {
				t.Fatalf("block %v, want the second lead tx, then the pooled one", got)
			}
			if r, _ := rs.Get(lead0.ID); r != planted || r.ContractID != TaskContractID || r.Status != status {
				t.Fatalf("the planted receipt changed: %+v", r)
			}
			if d := TxIDUniqueStats().ProductionSkipped - before; d != 1 {
				t.Fatalf("ProductionSkipped rose by %d, want 1", d)
			}
			if r, ok := rs.Get(lead1.ID); !ok || r.Status != ReceiptSuccess || r.IndexInBlock != 0 {
				t.Fatalf("second lead tx: receipt %+v", r)
			}
			if _, ok := pool.Get(lead0.ID); ok || pool.Size() != 0 {
				t.Fatalf("pool %d after the block (the dropped lead tx pending: %v)", pool.Size(), ok)
			}
		})
	}
}

// When receipts take the whole lead and no pending transaction is tried (an
// empty pool, or only one larger than the budget), ProduceBlockLead returns
// exactly "no transactions to include", which the block driver knows as SAFE,
// on the live and on the pre-seal path. Nothing is written or removed.
func TestProduceBlockLeadWholeLeadTakenIsNothingToInclude(t *testing.T) {
	for _, tc := range []struct {
		name           string
		whale, preSeal bool
	}{
		{name: "empty pool"},
		{name: "only an oversize tx", whale: true},
		{name: "only an oversize tx, pre-seal", whale: true, preSeal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bp, pool, rs := i8Producer(t, 500, map[string]float64{MiningRewardFunderAddress: 100, "whale": 10}, mempool.DefaultConfig())
			if tc.preSeal {
				bp.SetPreSealBFTRound(func(*Block) error { return nil })
			}
			var whale *mempool.Tx
			if tc.whale {
				whale = i8SmallTx("whale-tx", "whale", 0, 5)
				whale.Payload = make([]byte, 300*1024)
				i8Add(t, pool, whale)
			}
			lead := i8Reward(7, "miner-a")
			planted := i8Plant(t, rs, lead.ID, ReceiptSuccess)
			before := TxIDUniqueStats().ProductionSkipped
			if _, err := bp.ProduceBlockLead([]*mempool.Tx{lead}); err == nil || err.Error() != "no transactions to include" {
				t.Fatalf("err = %v, want exactly \"no transactions to include\"", err)
			}
			if d := TxIDUniqueStats().ProductionSkipped - before; d != 1 {
				t.Fatalf("ProductionSkipped rose by %d, want 1", d)
			}
			if r, _ := rs.Get(lead.ID); r != planted || rs.Count() != 1 || bp.HasTip() {
				t.Fatalf("receipts %d (planted one kept: %v), tip %v", rs.Count(), r == planted, bp.HasTip())
			}
			if _, ok := pool.Get(lead.ID); ok {
				t.Fatal("the lead entered the pool")
			}
			if !tc.whale {
				if pool.Size() != 0 {
					t.Fatalf("pool %d", pool.Size())
				}
				return
			}
			if got, ok := pool.Get(whale.ID); !ok || got != whale || pool.Size() != 1 {
				t.Fatalf("the oversize tx left the pool (pool %d)", pool.Size())
			}
		})
	}
}

// Review low (the budget's edge): a pending transaction whose span (its
// EncodedSize plus its comma) is exactly the bytes left goes in, and the
// pending transactions of the block then take exactly BlockPoolTxBudgetBytes.
// One a byte larger is not tried: it stays pending with no receipt and holds
// its sender, while another sender's smaller one still goes in.
func TestProduceBlockLeadBudgetBoundary(t *testing.T) {
	filler := func(i int) *mempool.Tx {
		return i8BigTx(fmt.Sprintf("filler-%02d", i), fmt.Sprintf("filler-%02d", i), 0, 2, "")
	}
	k := BlockPoolTxBudgetBytes / i8Span(filler(0))
	left := BlockPoolTxBudgetBytes - k*i8Span(filler(0))
	// sized is a transaction of sender "edge" whose span is exactly want:
	// its Recipient is padded with plain ASCII, one byte per character.
	sized := func(id string, nonce uint64, want int) *mempool.Tx {
		tx := i8SmallTx(id, "edge", nonce, 1)
		tx.Recipient += strings.Repeat("r", want-i8Span(tx))
		if i8Span(tx) != want {
			t.Fatalf("setup: %s spans %d, want %d", id, i8Span(tx), want)
		}
		return tx
	}
	for _, over := range []int{0, 1} {
		t.Run(fmt.Sprintf("span = bytes left + %d", over), func(t *testing.T) {
			funded := map[string]float64{"edge": 10, "other": 10}
			var fillers []*mempool.Tx
			for i := 0; i < k; i++ {
				fillers = append(fillers, filler(i))
				funded[fillers[i].Sender] = 10
			}
			edge := sized("edge-n0", 0, left+over)
			edgeNext := i8SmallTx("edge-n1", "edge", 1, 1) // it would fit
			other := i8SmallTx("other-small", "other", 0, 0.5)
			bp, pool, rs := i8Producer(t, 500, funded, mempool.DefaultConfig())
			i8Add(t, pool, fillers...)
			i8Add(t, pool, edge, edgeNext)
			if over == 1 {
				i8Add(t, pool, other)
			}
			if i8Span(edgeNext) > left || i8Span(other) > left {
				t.Fatalf("setup: %d bytes left; edge's next nonce %d, other %d", left, i8Span(edgeNext), i8Span(other))
			}
			blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)})
			if err != nil {
				t.Fatalf("ProduceBlockLead: %v", err)
			}
			for _, tx := range fillers {
				if !included(blk, tx.ID) {
					t.Fatalf("filler %s left out", tx.ID)
				}
			}
			if over == 0 {
				if !included(blk, edge.ID) || included(blk, edgeNext.ID) {
					t.Fatalf("block %v: want the fillers and the tx that fills the budget", i8IDs(blk.Transactions))
				}
				if used := i8PooledBytes(blk, 1); used != BlockPoolTxBudgetBytes {
					t.Fatalf("pooled txs take %d bytes, want exactly %d", used, BlockPoolTxBudgetBytes)
				}
				return
			}
			for _, tx := range []*mempool.Tx{edge, edgeNext} {
				_, hasReceipt := rs.Get(tx.ID)
				if got, ok := pool.Get(tx.ID); included(blk, tx.ID) || hasReceipt || !ok || got != tx {
					t.Fatalf("%s: included=%v receipt=%v pending=%v; want it untried and pending", tx.ID, included(blk, tx.ID), hasReceipt, ok)
				}
			}
			if !included(blk, other.ID) {
				t.Fatalf("the other sender's small tx was left out: %v", i8IDs(blk.Transactions))
			}
			if used := i8PooledBytes(blk, 1); used != k*i8Span(fillers[0])+i8Span(other) {
				t.Fatalf("pooled txs take %d bytes", used)
			}
		})
	}
}

// i8Pair is a producer and an unchanged follower that start from the same
// state.
type i8Pair struct {
	p, f       *BlockProducer
	pool       *mempool.Mempool
	prs        *ReceiptStore
	pApp, fApp ChainReplayApplier
}

func newI8Pair(t *testing.T, mk func() (ChainReplayApplier, func(addr string, cell float64)), funded map[string]float64) *i8Pair {
	t.Helper()
	pApp, pFund := mk()
	fApp, fFund := mk()
	for addr, cell := range funded {
		pFund(addr, cell)
		fFund(addr, cell)
	}
	pool := mempool.New(mempool.DefaultConfig())
	p := NewBlockProducer(pool, pApp, DefaultProducerConfig())
	prs := NewReceiptStore()
	p.SetAppendReceiptStore(prs)
	f := NewBlockProducer(mempool.New(mempool.DefaultConfig()), fApp, DefaultProducerConfig())
	f.SetAppendReceiptStore(NewReceiptStore())
	return &i8Pair{p: p, f: f, pool: pool, prs: prs, pApp: pApp, fApp: fApp}
}

// seal makes a ProduceBlockLead block on the producer and appends the block
// the follower decodes from its JSON.
func (pr *i8Pair) seal(t *testing.T, lead *mempool.Tx) *Block {
	t.Helper()
	blk, err := pr.p.ProduceBlockLead([]*mempool.Tx{lead})
	if err != nil {
		t.Fatalf("ProduceBlockLead at %d: %v", pr.p.TipHeight()+1, err)
	}
	if blk.Transactions[0].ID != lead.ID {
		t.Fatalf("block %d starts with %s, want the lead", blk.Height, blk.Transactions[0].ID)
	}
	if used := i8PooledBytes(blk, 1); used > BlockPoolTxBudgetBytes {
		t.Fatalf("block %d: pooled txs take %d bytes", blk.Height, used)
	}
	raw, err := json.Marshal(blk)
	if err != nil {
		t.Fatal(err)
	}
	var wire Block
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if err := pr.f.TryAppendExternalBlock(&wire); err != nil {
		t.Fatalf("unchanged follower refused block %d: %v", blk.Height, err)
	}
	got, ok := pr.f.LatestBlock()
	if !ok || got.Height != blk.Height || got.Hash != blk.Hash || got.StateRoot != blk.StateRoot {
		t.Fatalf("follower tip %+v, producer block %d %s %s", got, blk.Height, blk.Hash, blk.StateRoot)
	}
	if a, b := pr.pApp.StateRoot(), pr.fApp.StateRoot(); a != b {
		t.Fatalf("block %d: applier roots differ: %s vs %s", blk.Height, a, b)
	}
	return blk
}

// The consensus differential: every ProduceBlockLead block (a lead, failures,
// deferrals, a held sender, an oversize tx, several families) is accepted by
// an unchanged follower with the same hash and state root, on the test
// applier and on the production applier (accounts with nonces).
func TestProduceBlockLeadBlocksAppendOnUnchangedFollower(t *testing.T) {
	withPoEActivation(t, 1)
	withTxIDUnique(t, 1)
	appliers := map[string]func() (ChainReplayApplier, func(string, float64)){
		"testApplier": func() (ChainReplayApplier, func(string, float64)) {
			a := &testApplier{balances: map[string]float64{}}
			return a, func(addr string, cell float64) { a.balances[addr] = cell }
		},
		"EnrollmentAwareApplier": func() (ChainReplayApplier, func(string, float64)) {
			accounts := NewAccountStore()
			return NewEnrollmentAwareApplier(accounts, nil), func(addr string, cell float64) { accounts.Credit(addr, cell) }
		},
	}
	for name, mk := range appliers {
		t.Run(name, func(t *testing.T) {
			funded := map[string]float64{MiningRewardFunderAddress: 1, "dual": 10, "whale": 10}
			var txs []*mempool.Tx
			for i := 0; i < 10; i++ { // small, first by fee
				s := fmt.Sprintf("small-%02d", i)
				funded[s] = 10
				txs = append(txs, i8SmallTx("small-tx-"+s, s, 0, 0.03))
			}
			for i := 0; i < 8; i++ { // unfunded: they fail
				txs = append(txs, i8SmallTx(fmt.Sprintf("broke-tx-%d", i), fmt.Sprintf("broke-%d", i), 0, 0.5))
			}
			for i := 0; i < 20; i++ { // big: more than one block's budget
				s := fmt.Sprintf("big-%02d", i)
				funded[s] = 10
				txs = append(txs, i8BigTx("big-tx-"+s, s, 0, 0.02, ""))
			}
			// dual's nonce 0 is deferred behind the big txs; its nonce 1 must
			// wait for it.
			dual0 := i8BigTx("dual-n0", "dual", 0, 0.01, "")
			dual1 := i8SmallTx("dual-n1", "dual", 1, 0.01)
			txs = append(txs, dual0, dual1)
			whale := i8SmallTx("whale-tx", "whale", 0, 1)
			whale.Payload = make([]byte, 300*1024)
			txs = append(txs, whale)
			// Two more families (the production applier refuses them: failures).
			for i := 0; i < 4; i++ {
				s := fmt.Sprintf("pulse-%d", i)
				funded[s] = 10
				txs = append(txs, i8BigTx("pulse-tx-"+s, s, 0, 0, PulseContractID))
			}
			for i := 0; i < 6; i++ {
				s := fmt.Sprintf("token-%d", i)
				funded[s] = 10
				txs = append(txs, i8BigTx("token-tx-"+s, s, 0, DustToCell(101), QSDM20ContractID))
			}
			pr := newI8Pair(t, mk, funded)
			pr.seal(t, i8Heartbeat(0)) // genesis
			i8Add(t, pr.pool, txs...)
			var blocks []*Block
			for n := uint64(1); n <= 5; n++ {
				blocks = append(blocks, pr.seal(t, i8Heartbeat(n)))
			}
			// dual: both committed, nonce 0 first, and nonce 1 never failed.
			r0, ok0 := pr.prs.Get(dual0.ID)
			r1, ok1 := pr.prs.Get(dual1.ID)
			if !ok0 || !ok1 || r0.Status != ReceiptSuccess || r1.Status != ReceiptSuccess ||
				r0.BlockHeight > r1.BlockHeight || (r0.BlockHeight == r1.BlockHeight && r0.IndexInBlock > r1.IndexInBlock) {
				t.Fatalf("dual: nonce 0 %+v, nonce 1 %+v", r0, r1)
			}
			if included(blocks[0], dual0.ID) || included(blocks[0], dual1.ID) {
				t.Fatal("dual's txs were not deferred in the first block: the test lost its point")
			}
			if _, ok := pr.pool.Get(whale.ID); !ok {
				t.Fatal("the oversize tx left the pool")
			}
			if _, ok := pr.prs.Get(whale.ID); ok {
				t.Fatal("the oversize tx was tried")
			}
			for i := 0; i < 8; i++ {
				if r, ok := pr.prs.Get(fmt.Sprintf("broke-tx-%d", i)); !ok || r.Status != ReceiptFailed {
					t.Fatalf("broke-tx-%d: receipt %+v", i, r)
				}
			}
			for i := 0; i < 20; i++ {
				id := fmt.Sprintf("big-tx-big-%02d", i)
				if r, ok := pr.prs.Get(id); !ok || r.Status != ReceiptSuccess {
					t.Fatalf("%s: receipt %+v", id, r)
				}
			}
		})
	}
}

// 64 budget-full blocks fit every limit of an unchanged node: the 1 MiB
// gossip topic and the 4 MiB journal line per block, and the 32 MiB catch-up
// decode per 64-block window.
func TestBudgetFullWindowFitsOldFollowerLimits(t *testing.T) {
	funded := map[string]float64{}
	var big []*mempool.Tx
	minSpan := 0
	for i := 0; i < 1200; i++ {
		sender := fmt.Sprintf("sender-%04d", i)
		funded[sender] = 10
		// Token txs and signed wallet transfers, taking turns.
		contract := QSDM20ContractID
		if i%2 == 1 {
			contract = WalletTransferContractID
		}
		tx := i8BigTx(fmt.Sprintf("big-tx-%04d", i), sender, 0, DustToCell(100), contract)
		big = append(big, tx)
		if s := i8Span(tx); minSpan == 0 || s < minSpan {
			minSpan = s
		}
	}
	bp, pool, _ := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, big...)
	const producerAuthStandIn = 9660 // a live block's producer_auth
	window := 0
	for n := uint64(0); n < 64; n++ {
		blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(n)})
		if err != nil {
			t.Fatalf("block %d: %v", n, err)
		}
		// Full: no pending tx fits in the bytes left.
		if used := i8PooledBytes(blk, 1); used > BlockPoolTxBudgetBytes || used <= BlockPoolTxBudgetBytes-minSpan {
			t.Fatalf("block %d: %d pooled bytes, want a full budget", n, used)
		}
		raw, err := json.Marshal(blk)
		if err != nil {
			t.Fatal(err)
		}
		size := len(raw) + producerAuthStandIn
		if size >= 1<<20 {
			t.Fatalf("block %d: %d bytes, over the 1 MiB gossip topic", n, size)
		}
		window += size + 1
	}
	if window >= 32<<20 {
		t.Fatalf("64 blocks take %d bytes, over the 32 MiB catch-up decode", window)
	}
	t.Logf("64 budget-full blocks: %d bytes (%.1f MiB); %d txs left pending", window, float64(window)/(1<<20), pool.Size())
}

func TestJournalLoadersAcceptLineOver4MiB(t *testing.T) {
	genesis := &Block{Height: 0, Timestamp: i8Time, Transactions: []*mempool.Tx{i8Heartbeat(0)}, StateRoot: "i8-root-0", ProducerID: "i8"}
	genesis.Hash = computeBlockHash(genesis)
	heavy := i8SmallTx("heavy-payload", "payer", 0, 0)
	heavy.Payload = make([]byte, 4<<20)
	b1 := &Block{Height: 1, PrevHash: genesis.Hash, Timestamp: i8Time.Add(10 * time.Second),
		Transactions: []*mempool.Tx{heavy}, StateRoot: "i8-root-1", ProducerID: "i8"}
	b1.Hash = computeBlockHash(b1)
	var data []byte
	for _, b := range []*Block{genesis, b1} {
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		if b == b1 && len(raw) <= 4<<20 {
			t.Fatalf("setup: block 1 is only %d bytes", len(raw))
		}
		data = append(append(data, raw...), '\n')
	}
	path := filepath.Join(t.TempDir(), "qsdm_chain.ndjson")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	blocks, err := LoadChainNDJSON(path)
	if err != nil || len(blocks) != 2 {
		t.Fatalf("LoadChainNDJSON: %d blocks, %v", len(blocks), err)
	}
	if blocks[1].Hash != b1.Hash || computeBlockHash(blocks[1]) != b1.Hash || len(blocks[1].Transactions[0].Payload) != 4<<20 {
		t.Fatal("LoadChainNDJSON: block 1 differs")
	}
	jc, err := CheckJournal(path, nil)
	if err != nil || jc.LoadErr != nil || len(jc.Blocks) != 2 || jc.BadHash != -1 {
		t.Fatalf("CheckJournal: err %v, %+v", err, jc)
	}
}

// Review low: since the limit is 64 MiB, no other test gives a journal reader
// a line over MaxJournalLineBytes (the CheckJournal parity case of a 4 MiB
// line now parses). A line of MaxJournalLineBytes+1 bytes after valid blocks
// still fails every reader with bufio.ErrTooLong, never as a shorter chain:
// LoadChainNDJSON and CheckJournal report the same error with the blocks
// before the line, and LoadVerifiedJournal returns no chain.
func TestJournalLoadersRefuseLineOverMax(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a 64 MiB journal line and reads it four times")
	}
	f := newJournalFixture(t, 8) // a valid producer-transition journal
	valid, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "qsdm_chain.ndjson")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(out, 1<<20)
	head, tail := `{"height":8,"x":"`, `"}`
	chunk := strings.Repeat("a", 1<<20)
	w.Write(valid)
	w.WriteString(head)
	for n := MaxJournalLineBytes + 1 - len(head) - len(tail); n > 0; {
		m := min(n, len(chunk))
		w.WriteString(chunk[:m])
		n -= m
	}
	w.WriteString(tail + "\n")
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() != int64(len(valid)+MaxJournalLineBytes+2) {
		t.Fatalf("setup: journal of %v bytes (%v)", st, err)
	}

	blocks, loadErr := LoadChainNDJSON(path)
	if !errors.Is(loadErr, bufio.ErrTooLong) || len(blocks) != len(f.blocks) {
		t.Fatalf("LoadChainNDJSON: %d blocks, %v; want the %d before the long line and bufio.ErrTooLong", len(blocks), loadErr, len(f.blocks))
	}
	for _, policy := range []*producerpolicy.Transition{nil, f.policy} {
		jc, err := CheckJournal(path, policy)
		if err != nil {
			t.Fatalf("CheckJournal (transition %v): %v", policy != nil, err)
		}
		if jc.LoadErr == nil || jc.LoadErr.Error() != loadErr.Error() || !errors.Is(jc.LoadErr, bufio.ErrTooLong) ||
			len(jc.Blocks) != len(blocks) || jc.Verified != nil {
			t.Fatalf("CheckJournal (transition %v): LoadErr %v, %d blocks, verified %v; LoadChainNDJSON: %v",
				policy != nil, jc.LoadErr, len(jc.Blocks), jc.Verified != nil, loadErr)
		}
	}
	bp := NewBlockProducer(mempool.New(mempool.DefaultConfig()), newTestApplier(), DefaultProducerConfig())
	if err := bp.SetProducerTransition(f.policy); err != nil {
		t.Fatal(err)
	}
	if v, err := bp.LoadVerifiedJournal(path); v != nil || !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("LoadVerifiedJournal: chain %v, %v; want no chain and bufio.ErrTooLong", v != nil, err)
	}
}

// Guard: ProduceBlock (genesis, and every caller but the block driver) keeps
// its old behaviour: neither the byte budget nor the token count applies.
func TestProduceBlockStillDrainsWithoutBudget(t *testing.T) {
	funded := map[string]float64{}
	var big []*mempool.Tx
	for i := 0; i < 40; i++ {
		sender := fmt.Sprintf("big-sender-%02d", i)
		funded[sender] = 10
		big = append(big, i8BigTx(fmt.Sprintf("big-tx-%02d", i), sender, 0, 0.000001, QSDM20ContractID))
	}
	bp, pool, _ := i8Producer(t, 500, funded, mempool.DefaultConfig())
	i8Add(t, pool, big...)
	blk, err := bp.ProduceBlock()
	if err != nil {
		t.Fatalf("ProduceBlock: %v", err)
	}
	if len(blk.Transactions) != 40 || pool.Size() != 0 {
		t.Fatalf("ProduceBlock took %d of 40 (pool %d): the budget or the token cap reached the old path", len(blk.Transactions), pool.Size())
	}
	if i8PooledBytes(blk, 0) <= BlockPoolTxBudgetBytes || len(blk.Transactions) <= QSDM20MaxTxsPerBlock {
		t.Fatal("setup: 40 big token txs fit the budget and the cap, so the test shows nothing")
	}
}

// Critic gap 32 (a lead and a pending transaction with one ID): a pending
// transaction that carries the ID of a lead transaction, whether that one
// applies, fails, is cut at MaxTxPerBlock or is dropped for a receipt that
// owns its ID, leaves the pool with no receipt and is never tried. The
// receipt under the ID is the lead's (or, for the dropped one, the receipt
// that owns the ID), each drop is counted, no receipt is refused, and the
// other pending transactions still go in.
func TestProduceBlockLeadDropsPendingTxWithALeadID(t *testing.T) {
	for _, tc := range []struct {
		name    string
		maxTx   int
		funder  float64 // the funder's balance; at 0 every reward fails
		poe     bool    // PoE and the all-contract ID rule active, as on the network
		nLead   int     // rewards in the lead
		taken   int     // the lead tx whose ID the pending tx carries
		planted bool    // a failed task receipt owns the taken ID; the pending tx is a task tx
		skipped uint64  // the rise of ProductionSkipped
	}{
		{name: "the lead tx applies", maxTx: 500, funder: 100, nLead: 1, skipped: 1},
		{name: "the lead tx applies, PoE and the ID rule active", maxTx: 500, funder: 100, poe: true, nLead: 1, skipped: 1},
		{name: "the lead tx fails", maxTx: 500, nLead: 1, skipped: 1},
		{name: "the lead tx is cut at MaxTxPerBlock", maxTx: 2, funder: 100, nLead: 3, taken: 2, skipped: 1},
		// The receipt drops the lead tx; the pending tx, of the receipt's own
		// contract, would pass the receipt check, so only the lead ID keeps
		// it out. Two drops: the lead tx and the pending tx.
		{name: "the lead tx is dropped for a receipt", maxTx: 500, funder: 100, nLead: 2, planted: true, skipped: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.poe {
				withPoEActivation(t, 1)
				withTxIDUnique(t, 1)
			}
			funded := map[string]float64{MiningRewardFunderAddress: tc.funder, "squatter": 10, "payer": 10}
			bp, pool, rs := i8Producer(t, tc.maxTx, funded, mempool.DefaultConfig())
			if tc.poe { // the rules govern from height 1
				if _, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)}); err != nil {
					t.Fatalf("genesis: %v", err)
				}
			}
			var lead []*mempool.Tx
			for i := 0; i < tc.nLead; i++ {
				lead = append(lead, i8Reward(uint64(7+i), fmt.Sprintf("miner-%d", i)))
			}
			taken := lead[tc.taken]
			squat := i8SmallTx(taken.ID, "squatter", 0, 5) // it pays more than other
			var planted *TxReceipt
			if tc.planted {
				planted = i8Plant(t, rs, taken.ID, ReceiptFailed)
				squat.ContractID = TaskContractID
				if receiptBlocksInclusion(rs, squat) || !receiptBlocksInclusion(rs, taken) {
					t.Fatal("setup: the receipt must drop the lead tx and let the pending tx through")
				}
			}
			other := i8SmallTx("pooled-tx", "payer", 0, 1)
			i8Add(t, pool, squat, other)
			before := TxIDUniqueStats()
			blk, err := bp.ProduceBlockLead(lead)
			if err != nil {
				t.Fatalf("ProduceBlockLead: %v", err)
			}
			for _, tx := range blk.Transactions {
				if tx == squat {
					t.Fatalf("the pending tx with a lead ID is in the block: %v", i8IDs(blk.Transactions))
				}
			}
			if got, ok := pool.Get(squat.ID); ok && got == squat {
				t.Fatal("the pending tx with a lead ID is still pending")
			}
			if bal := bp.applier.(*testApplier).balances["squatter"]; bal != 10 {
				t.Fatalf("the squatter's balance is %v: its tx was applied", bal)
			}
			after := TxIDUniqueStats()
			if d := after.ProductionSkipped - before.ProductionSkipped; d != tc.skipped {
				t.Fatalf("ProductionSkipped rose by %d, want %d", d, tc.skipped)
			}
			if d := after.ReceiptsKept - before.ReceiptsKept; d != 0 {
				t.Fatalf("ReceiptsKept rose by %d: the pending tx was tried under the lead's ID", d)
			}
			r, hasReceipt := rs.Get(taken.ID)
			switch {
			case tc.taken >= tc.maxTx: // cut: not in this block, no receipt, the other tx not tried
				if hasReceipt || included(blk, taken.ID) || len(blk.Transactions) != tc.maxTx {
					t.Fatalf("block %v, receipt %+v", i8IDs(blk.Transactions), r)
				}
				if got, ok := pool.Get(other.ID); !ok || got != other || pool.Size() != 1 {
					t.Fatalf("the other pending tx was not left as it was (pool %d)", pool.Size())
				}
				return
			case tc.planted: // dropped: the planted receipt stays, and the next lead tx leads
				next := lead[tc.taken+1]
				nr, nextOK := rs.Get(next.ID)
				if !hasReceipt || r != planted || included(blk, taken.ID) || blk.Transactions[0] != next ||
					!nextOK || nr.Status != ReceiptSuccess || nr.IndexInBlock != 0 {
					t.Fatalf("block %v, receipt %+v (planted %+v), next lead receipt %+v", i8IDs(blk.Transactions), r, planted, nr)
				}
			case tc.funder == 0: // failed: the lead's TxFailed receipt
				if !hasReceipt || r.Status != ReceiptFailed || r.ContractID != MiningRewardContractID ||
					r.BlockHeight != blk.Height || r.IndexInBlock != len(blk.Transactions) {
					t.Fatalf("receipt under the lead ID: %+v", r)
				}
			default: // applied: the lead's receipt, first in the block
				if !hasReceipt || r.Status != ReceiptSuccess || r.ContractID != MiningRewardContractID ||
					r.BlockHeight != blk.Height || r.IndexInBlock != 0 || blk.Transactions[0] != taken ||
					len(r.Logs) != 1 || r.Logs[0].Data["sender"] != MiningRewardFunderAddress || r.Logs[0].Data["recipient"] != taken.Recipient {
					t.Fatalf("receipt under the lead ID: %+v", r)
				}
			}
			if !included(blk, other.ID) || pool.Size() != 0 {
				t.Fatalf("block %v, pool %d: want the other pending tx in the block", i8IDs(blk.Transactions), pool.Size())
			}
		})
	}
}
