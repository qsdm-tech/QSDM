package chain

import (
	"crypto/sha256"
	"encoding/binary"
	"sort"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// BlockPoolTxBudgetBytes is producer policy, not a consensus rule. It is the
// most block-JSON bytes that the mempool transactions of one block made by
// ProduceBlockLead may take. Each transaction counts as mempool.EncodedSize
// + 1 (its separating comma), charged only when it applies. A failed one
// costs an attempt (MaxTxPerBlock) but no bytes. The block driver's lead is
// not counted. Followers check no size. Every big signed transaction
// shares the budget; QSDM20MaxTxsPerBlock token transactions fit inside it.
const BlockPoolTxBudgetBytes = 262144

// QSDM20MaxTxsPerBlock is producer policy, not a consensus rule: the most
// qsdm/token/v1 transactions one block made by ProduceBlockLead carries.
// 16 is about 96 a minute for the whole network. A token transaction counts only
// when it applies, as for BlockPoolTxBudgetBytes; a failed one costs an
// attempt (MaxTxPerBlock) but does not count. The block driver's lead never
// counts. Followers check no count.
const QSDM20MaxTxsPerBlock = 16

// blockBudget decides, transaction by transaction, what ProduceBlockLead
// tries. txs[0:nLead] is the lead and is always tried. A mempool transaction
// is tried while attempts remain, its sender is not held, its size plus a
// comma fits in the bytes left and, for a token transaction, fewer than
// QSDM20MaxTxsPerBlock token transactions have applied. charge spends the
// bytes, and counts a token transaction, once it has applied. A transaction
// that is not tried for its size or the token count holds its sender, so no
// later nonce of that sender is tried before it.
type blockBudget struct {
	nLead    int
	attempts int
	bytes    int
	tokens   int // token transactions applied (QSDM20MaxTxsPerBlock)
	sizes    map[*mempool.Tx]int
	held     map[string]struct{}
	tried    int           // lead plus mempool transactions tried
	consumed []*mempool.Tx // mempool transactions tried; they leave the pool after the append
}

func newBlockBudget(nLead, maxTx int, sizes map[*mempool.Tx]int) *blockBudget {
	attempts := maxTx - nLead
	if attempts < 0 {
		attempts = 0
	}
	return &blockBudget{nLead: nLead, attempts: attempts, bytes: BlockPoolTxBudgetBytes,
		sizes: sizes, held: map[string]struct{}{}}
}

func (b *blockBudget) admit(i int, tx *mempool.Tx) bool {
	if i < b.nLead {
		b.tried++
		return true
	}
	if tx == nil || b.attempts <= 0 {
		return false
	}
	if tx.Sender != "" {
		if _, held := b.held[tx.Sender]; held {
			return false
		}
	}
	if b.sizes[tx]+1 > b.bytes || (tx.ContractID == QSDM20ContractID && b.tokens >= QSDM20MaxTxsPerBlock) {
		if tx.Sender != "" {
			b.held[tx.Sender] = struct{}{}
		}
		return false
	}
	b.attempts--
	b.tried++
	b.consumed = append(b.consumed, tx)
	return true
}

func (b *blockBudget) charge(i int, tx *mempool.Tx) {
	if i < b.nLead {
		return
	}
	b.bytes -= b.sizes[tx] + 1
	if tx.ContractID == QSDM20ContractID {
		b.tokens++
	}
}

// selectLedLocked returns ProduceBlockLead's candidates and their budget. The
// lead comes first (a private copy, with receipt collisions dropped as
// ProduceBlock drops them, then cut to MaxTxPerBlock). Every pending mempool
// transaction follows, in orderBlockCandidates order and then per-sender
// nonce order. Pending transactions stay in the pool, except two kinds, which
// are removed now and discarded without a receipt (counted as
// productionSkipped):
//   - those whose ID a receipt already owns, as ProduceBlock discards them;
//   - those that carry the ID of a lead transaction, any of lead (also one
//     dropped or cut here). The lead never enters the pool, so such a
//     transaction is another one under the block driver's ID: tried after
//     the lead, it would fail on the ID or, when the lead transaction failed
//     or was cut, could take the ID from it.
//
// The caller holds bp.mu.
func (bp *BlockProducer) selectLedLocked(lead []*mempool.Tx, height uint64) ([]*mempool.Tx, *blockBudget) {
	leadIDs := make(map[string]bool, len(lead))
	for _, tx := range lead {
		if tx != nil && tx.ID != "" {
			leadIDs[tx.ID] = true
		}
	}
	lead = dropReceiptCollisions(append([]*mempool.Tx(nil), lead...), bp.appendReceipts)
	if len(lead) > bp.maxTxBlock {
		lead = lead[:bp.maxTxBlock]
	}
	cands := bp.pool.Pending()
	kept := cands[:0]
	var collided []*mempool.Tx
	for _, c := range cands {
		if receiptBlocksInclusion(bp.appendReceipts, c.Tx) || (c.Tx != nil && leadIDs[c.Tx.ID]) {
			txIDStats.productionSkipped.Add(1)
			collided = append(collided, c.Tx)
			continue
		}
		kept = append(kept, c)
	}
	bp.pool.RemoveTxs(collided)
	pooled, sizes := orderBlockCandidates(kept, height)
	orderSenderNonces(pooled)
	txs := make([]*mempool.Tx, 0, len(lead)+len(pooled))
	txs = append(txs, lead...)
	txs = append(txs, pooled...)
	return txs, newBlockBudget(len(lead), bp.maxTxBlock, sizes)
}

// orderBlockCandidates is the order in which ProduceBlockLead tries pending
// transactions. This is producer policy: followers check no order.
//
// Contract families (ContractID) take turns, one transaction each per round,
// so a backlog in one family cannot keep the others out of the shared byte
// budget. Families are sorted by ContractID, and the family that starts each
// round rotates with height.
//
// Inside a family two lanes take turns the same way: the transactions that
// pay no more than the family's fee floor (feeFloorCell) and those that pay
// more. The lane that starts rotates with height. So a few fee-paying
// transactions cannot keep every fee-0 one (a Hive CELL send, a task action)
// or every floor-fee token transaction out of their family's share.
//
// Inside a lane senders take turns (senderTurns): each round takes the lowest
// nonce left of every sender, so one sender's backlog cannot fill the lane.
// In the paying lane a round puts the higher fee first. Then:
//   - qsdm/token/v1 goes in arrival order (byArrival: AddedAt, then
//     admission). A token sender never has more than one token transaction
//     pending (admission takes only the committed nonce, and the pool one
//     transaction per sender and nonce), so there is no backlog to take
//     turns past, and the token route queues at most 960. In arrival order
//     a full queue drains in 60 blocks at QSDM20MaxTxsPerBlock (about 120
//     for the floor lane while paying transactions take every other turn),
//     inside the mempool's 30-minute eviction (about 180 blocks). A fresh
//     random order every block would leave some of them waiting past it,
//     to be evicted with no receipt.
//   - Every other family goes in senderRotation order, which changes with
//     every height, not in arrival order, so a sender who arrives later does
//     not wait behind another sender's backlog.
func orderBlockCandidates(cands []mempool.Candidate, height uint64) ([]*mempool.Tx, map[*mempool.Tx]int) {
	sizes := make(map[*mempool.Tx]int, len(cands))
	lanes := make(map[string]*[2][]mempool.Candidate) // per family: at the fee floor, above it
	for _, c := range cands {
		if c.Tx == nil {
			continue
		}
		sizes[c.Tx] = c.Size
		f := lanes[c.Tx.ContractID]
		if f == nil {
			f = new([2][]mempool.Candidate)
			lanes[c.Tx.ContractID] = f
		}
		lane := 0
		if c.Tx.Fee > feeFloorCell(c.Tx.ContractID) {
			lane = 1
		}
		f[lane] = append(f[lane], c)
	}
	families := make([]string, 0, len(lanes))
	for f := range lanes {
		families = append(families, f)
	}
	sort.Strings(families)
	seqs := make([][]*mempool.Tx, 0, len(families))
	for _, f := range families {
		byArrival := f == QSDM20ContractID
		var turns [][]*mempool.Tx
		for lane, cs := range lanes[f] {
			if len(cs) > 0 {
				turns = append(turns, senderTurns(cs, height, lane == 1, byArrival))
			}
		}
		seqs = append(seqs, takeTurns(turns, height))
	}
	return takeTurns(seqs, height), sizes
}

// feeFloorCell is the lowest fee (CELL) a transaction of the contract family
// can carry: QSDM20MinFeeDust for a token transaction, 0 for every other
// family. A NaN fee is not above it.
func feeFloorCell(contractID string) float64 {
	if contractID == QSDM20ContractID {
		return DustToCell(QSDM20MinFeeDust)
	}
	return 0
}

// senderTurns orders one lane of a family. Each round takes the next
// transaction (lowest nonce first) of every sender that has one left. Within
// a round the higher fee goes first when byFee is set. Then, when byArrival
// is set, the earlier AddedAt and then the earlier admission (Seq);
// otherwise senderRotation order and then the earlier admission. A
// transaction without a sender is a sender of its own.
func senderTurns(cands []mempool.Candidate, height uint64, byFee, byArrival bool) []*mempool.Tx {
	type queue struct {
		key string // senderRotation; "" when byArrival
		txs []mempool.Candidate
	}
	rotation := func(name string) string {
		if byArrival {
			return ""
		}
		return senderRotation(name, height)
	}
	bySender := make(map[string]*queue)
	queues := make([]*queue, 0, len(cands))
	for _, c := range cands {
		var q *queue
		if s := c.Tx.Sender; s != "" {
			if q = bySender[s]; q == nil {
				q = &queue{key: rotation(s)}
				bySender[s] = q
				queues = append(queues, q)
			}
		} else {
			q = &queue{key: rotation(c.Tx.ID)}
			queues = append(queues, q)
		}
		q.txs = append(q.txs, c)
	}
	for _, q := range queues {
		sort.Slice(q.txs, func(i, j int) bool {
			a, b := q.txs[i], q.txs[j]
			if a.Tx.Nonce != b.Tx.Nonce {
				return a.Tx.Nonce < b.Tx.Nonce
			}
			if a.Tx.ID != b.Tx.ID {
				return a.Tx.ID < b.Tx.ID
			}
			return a.Seq < b.Seq
		})
	}
	// Longest queue first: round r then takes the first live queues.
	sort.Slice(queues, func(i, j int) bool { return len(queues[i].txs) > len(queues[j].txs) })
	out := make([]*mempool.Tx, 0, len(cands))
	round := make([]*queue, 0, len(queues))
	live := len(queues)
	for r := 0; ; r++ {
		for live > 0 && len(queues[live-1].txs) <= r {
			live--
		}
		if live == 0 {
			return out
		}
		round = append(round[:0], queues[:live]...)
		sort.Slice(round, func(i, j int) bool {
			a, b := round[i].txs[r].Tx, round[j].txs[r].Tx
			if byFee && a.Fee != b.Fee {
				return a.Fee > b.Fee
			}
			if byArrival {
				if !a.AddedAt.Equal(b.AddedAt) {
					return a.AddedAt.Before(b.AddedAt)
				}
			} else if round[i].key != round[j].key {
				return round[i].key < round[j].key
			}
			return round[i].txs[r].Seq < round[j].txs[r].Seq
		})
		for _, q := range round {
			out = append(out, q.txs[r].Tx)
		}
	}
}

// senderRotation is the key that orders senders within a round:
// sha256(sender || height as 8 big-endian bytes). It changes with every
// height and favours no sender, whenever it arrived.
func senderRotation(sender string, height uint64) string {
	b := make([]byte, len(sender), len(sender)+8)
	copy(b, sender)
	sum := sha256.Sum256(binary.BigEndian.AppendUint64(b, height))
	return string(sum[:])
}

// takeTurns merges seqs, one element of each per round, every round starting
// with seqs[height % len(seqs)].
func takeTurns(seqs [][]*mempool.Tx, height uint64) []*mempool.Tx {
	n, longest := 0, 0
	for _, s := range seqs {
		n += len(s)
		if len(s) > longest {
			longest = len(s)
		}
	}
	out := make([]*mempool.Tx, 0, n)
	if len(seqs) == 0 {
		return out
	}
	start := int(height % uint64(len(seqs)))
	for r := 0; r < longest; r++ {
		for j := range seqs {
			if s := seqs[(start+j)%len(seqs)]; r < len(s) {
				out = append(out, s[r])
			}
		}
	}
	return out
}
