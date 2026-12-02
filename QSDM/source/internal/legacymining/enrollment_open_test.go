package legacymining

// the I7 enrollment policy, the Ledger's use of it, and
// AddOperatorKeys (the runtime half of S14b).

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// An unenroll (a sealed qsdm/enroll/v2 tx) between accept and seal (HL2 §1
// Q4, WP-D): with the enrollment policy the block is clean and every proof
// is paid; without it the same block trips the I7 FREEZE, as in HL1.
func TestLedgerV2EnrollmentTxInSealedBlock(t *testing.T) {
	for _, open := range []bool{true, false} {
		t.Run(map[bool]string{true: "policy open", false: "strict"}[open], func(t *testing.T) {
			view := newOTView().add("node-a", otHonest, true).add("node-b", otVictim, true)
			e := otNew(t, gtDir(t), otPublicConfig(), view, otOptions{})
			h := newLedgerHarnessRaw(t)
			l, err := NewLedger(LedgerConfig{Store: h.s, Guard: e.g, Accounts: h.accts, RewardCell: h.rewardCell,
				Families: TxFamilyPolicy{Enrollment: open}})
			if err != nil {
				t.Fatal(err)
			}
			h.l = l
			hash := e.g.ConfigHash()
			if err := h.l.Init(LedgerInit{Totals: Totals{ConfigSHA256: hash}, FunderBalance: h.funder().Balance, FunderNonce: h.funder().Nonce}); err != nil {
				t.Fatal(err)
			}
			var ids []ProofID
			for _, p := range [][2]string{{otHonest, "node-a"}, {otVictim, "node-b"}} {
				c, err := e.g.Precheck(mustProof(t, e, p[0], p[1]))
				if err != nil {
					t.Fatalf("Precheck: %v", err)
				}
				rec := ltV2Record(h, c.Owner, hash)
				rec.NodeID = c.NodeID
				if err := h.s.Accept(rec); err != nil {
					t.Fatal(err)
				}
				if err := h.l.Enqueue(rec); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, rec.ProofID)
			}
			_, txs, err := h.prepare()
			if err != nil {
				t.Fatalf("prepare: %v", err)
			}
			// The owner of node-a unenrolls in the same block that pays it.
			view.revoke("node-a")
			unenroll := &mempool.Tx{ID: "unenroll-node-a", Sender: otHonest, ContractID: enrollment.SignedContractID}
			_, err = h.seal(true, append(txs, unenroll)...)
			if open {
				if err != nil {
					t.Fatalf("seal: %v", err)
				}
				for _, id := range ids {
					if _, ok := h.l.paid[id]; !ok {
						t.Fatalf("%x not paid", id[:4])
					}
				}
				e.requireNoLatch0(t)
				if e.g.frozenCause != "" {
					t.Fatalf("frozen: %s", e.g.frozenCause)
				}
				return
			}
			if err == nil || !strings.HasPrefix(e.g.frozenCause, CauseTxFamily) {
				t.Fatalf("strict: err=%v frozen=%q, want the I7 FREEZE", err, e.g.frozenCause)
			}
		})
	}
}

type opFakeKeyStore struct {
	rows []OperatorKey
	err  error
	puts int
}

func (s *opFakeKeyStore) OperatorKeys() ([]OperatorKey, error) { return s.rows, nil }
func (s *opFakeKeyStore) PutOperatorKeys(keys []OperatorKey) (int, error) {
	s.puts++
	if s.err != nil {
		return 0, s.err
	}
	s.rows = append(s.rows, keys...)
	return len(keys), nil
}

// AddOperatorKeys adds new keys, writes only the new ones, keeps the index
// on a store error, and ignores a pair whose key does not hash to the owner.
func TestAddOperatorKeys(t *testing.T) {
	a, b, c := newOpSigner(t), newOpSigner(t), newOpSigner(t)
	keys := NewOperatorKeys()
	if _, err := keys.Add(a.owner, a.pub); err != nil {
		t.Fatal(err)
	}
	found := OperatorKeysFromBlocks([]*chain.Block{opBlock(7, opEnrollTx("ea", a.owner, a.pub), opEnrollTx("eb", b.owner, b.pub))}, nil)
	found = append(found, OperatorKey{Owner: c.owner, PublicKey: a.pub, Source: "bad"})
	st := &opFakeKeyStore{}
	rep, err := AddOperatorKeys(keys, st, found)
	if err != nil || rep.Found != 3 || rep.New != 1 || rep.Persisted != 1 || rep.Total != 2 {
		t.Fatalf("AddOperatorKeys = %+v, %v", rep, err)
	}
	if len(st.rows) != 1 || st.rows[0].Owner != b.owner || !strings.HasPrefix(st.rows[0].Source, "chain:qsdm/enroll/v2:eb") || st.rows[0].Height != 7 {
		t.Fatalf("persisted %+v", st.rows)
	}
	if _, ok := keys.Lookup(c.owner); ok {
		t.Fatal("a key that does not hash to its owner was indexed")
	}
	// Nothing new: no write.
	if rep, err := AddOperatorKeys(keys, st, found); err != nil || rep.New != 0 || st.puts != 1 {
		t.Fatalf("second run = %+v, %v (puts %d)", rep, err, st.puts)
	}
	// A store fault is returned after the index is updated; a nil store
	// writes nothing.
	d := newOpSigner(t)
	st.err = errors.New("disk I/O error")
	rep, err = AddOperatorKeys(keys, st, []OperatorKey{{Owner: d.owner, PublicKey: d.pub, Source: "chain:x", AddedNS: time.Now().UnixNano()}})
	if err == nil || rep.New != 1 || rep.Persisted != 0 {
		t.Fatalf("store fault = %+v, %v", rep, err)
	}
	if _, ok := keys.Lookup(d.owner); !ok {
		t.Fatal("store fault dropped the in-memory key")
	}
	e := newOpSigner(t)
	if rep, err := AddOperatorKeys(keys, nil, []OperatorKey{{Owner: e.owner, PublicKey: e.pub, Source: "chain:x"}}); err != nil || rep.New != 1 || rep.Persisted != 0 {
		t.Fatalf("nil store = %+v, %v", rep, err)
	}
	// HydrateOperatorKeys still writes nothing back when loading failed.
	h := &opFakeKeyStoreLoadErr{}
	f := newOpSigner(t)
	if rep, err := HydrateOperatorKeys(NewOperatorKeys(), h, []OperatorKey{{Owner: f.owner, PublicKey: f.pub, Source: "chain:x"}}); err == nil || rep.New != 1 || h.puts != 0 {
		t.Fatalf("hydrate with a load error = %+v, %v, puts %d", rep, err, h.puts)
	}
}

type opFakeKeyStoreLoadErr struct{ puts int }

func (s *opFakeKeyStoreLoadErr) OperatorKeys() ([]OperatorKey, error) {
	return nil, errors.New("load failed")
}
func (s *opFakeKeyStoreLoadErr) PutOperatorKeys(keys []OperatorKey) (int, error) {
	s.puts++
	return len(keys), nil
}
