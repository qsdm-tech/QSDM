package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/wallet"
)

// ---------------------------------------------------------------------------
// A signed fixture chain under a two-epoch producer schedule: blocks 0..2
// unsigned (the immutable prefix), 3..5 signed by A, 6.. signed by B after the
// checkpoint at 5. The consensus settings are the fixture config's.
// ---------------------------------------------------------------------------

const (
	fxTxContentRoot = 2
	fxSignedFrom    = 4 // signed_message_activation_height
	fxTaskSigFrom   = 7 // task_action_signature_activation_height
	fxEpochA        = 3
	fxEpochB        = 6
)

type fixture struct {
	dir     string
	cfg     string
	blocks  []*chain.Block
	lines   [][]byte
	journal string
	a, b    *chain.PersistentBFTSigner
}

func funderTx(id, recipient string, amount float64, contract string) *mempool.Tx {
	return &mempool.Tx{ID: id, Sender: chain.MiningRewardFunderAddress, Recipient: recipient, Amount: amount, ContractID: contract}
}

func heartbeat(h uint64) *mempool.Tx {
	return funderTx(fmt.Sprintf("hb-%d", h), chain.MiningRewardFunderAddress, 0, "")
}

// newSigner returns a wallet whose address is hex(sha256(public key)).
func newSigner(t *testing.T) *wallet.WalletService {
	t.Helper()
	ws, err := wallet.NewWalletService()
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func taskTx(t *testing.T, ws *wallet.WalletService, sender string, a chain.TaskAction, gas int64) *mempool.Tx {
	t.Helper()
	if ws != nil {
		a.Sender = ws.GetAddress()
	} else {
		a.Sender = sender
	}
	payload, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	tx := &mempool.Tx{ID: a.ID, Sender: a.Sender, Nonce: a.Nonce, ContractID: chain.TaskContractID, Payload: payload, GasLimit: gas}
	if ws != nil {
		msg, err := chain.CanonicalTaskActionSigningBytes(a)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := ws.SignData(msg)
		if err != nil {
			t.Fatal(err)
		}
		tx.Signature, tx.PublicKey = hex.EncodeToString(sig), hex.EncodeToString(ws.GetPublicKey())
	}
	return tx
}

func walletTx(t *testing.T, ws *wallet.WalletService, id string, nonce uint64) *mempool.Tx {
	t.Helper()
	env := wallet.TransactionData{ID: id, Sender: ws.GetAddress(),
		Recipient: strings.Repeat("a", 64), Amount: 3, Fee: 0.25, ParentCells: []string{"p"}, Nonce: nonce + 1,
		PublicKey: hex.EncodeToString(ws.GetPublicKey()), Timestamp: "2026-11-23T00:00:00Z"}
	canonical, err := env.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := ws.SignData(canonical)
	if err != nil {
		t.Fatal(err)
	}
	env.Signature = hex.EncodeToString(sig)
	payload, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return &mempool.Tx{ID: env.ID, Sender: env.Sender, Recipient: env.Recipient, Amount: env.Amount, Fee: env.Fee,
		Nonce: nonce, ContractID: chain.WalletTransferContractID, Payload: payload, Signature: env.Signature, PublicKey: env.PublicKey}
}

// buildFixture builds n blocks; txs gives each height's transactions.
func buildFixture(t *testing.T, n int, txs func(h uint64) []*mempool.Tx) *fixture {
	t.Helper()
	dir := t.TempDir()
	fx := &fixture{dir: dir}
	var err error
	if fx.a, err = chain.CreateBFTSigner(filepath.Join(dir, "a.key")); err != nil {
		t.Fatal(err)
	}
	if fx.b, err = chain.CreateBFTSigner(filepath.Join(dir, "b.key")); err != nil {
		t.Fatal(err)
	}
	chain.SetTxContentRootActivationHeight(fxTxContentRoot) // the config below sets the same
	prev := ""
	for h := uint64(0); h < uint64(n); h++ {
		blk := &chain.Block{Height: h, PrevHash: prev, Timestamp: time.Unix(1_700_000_000+int64(h)*10, 0).UTC(),
			StateRoot: fmt.Sprintf("root-%d", h)}
		if txs != nil {
			blk.Transactions = txs(h)
		}
		fx.sign(t, blk)
		prev = blk.Hash
		fx.blocks = append(fx.blocks, blk)
		line, err := json.Marshal(blk)
		if err != nil {
			t.Fatal(err)
		}
		fx.lines = append(fx.lines, line)
	}
	fx.journal = filepath.Join(dir, "journal.ndjson")
	fx.writeJournal(t, fx.journal, 0, n)
	prefix := bytes.Join(fx.lines[:fxEpochA], []byte("\n"))
	prefix = append(prefix, '\n')
	sum := sha256.Sum256(prefix)
	fx.cfg = filepath.Join(dir, "core.toml")
	cfg := fmt.Sprintf(`[node]
role = "validator"
mining_enabled = false

[network]
port = 14001
bind_address = "127.0.0.1"
bootstrap_peers = []

[storage]
type = "sqlite"
sqlite_path = "/var/lib/qsdm-follower/qsdm.db"

[api]
port = 8080
bind_address = "127.0.0.1"

[consensus]
require_signed_votes = true
signed_message_activation_height = %d
task_action_signature_activation_height = %d
tx_content_root_activation_height = %d

[consensus.producer_transition]
version = 2
historical_prefix_bytes = %d
historical_prefix_sha256 = "%s"

[[consensus.producer_transition.epochs]]
from_height = %d
producer_id = "%s"

[[consensus.producer_transition.epochs]]
from_height = %d
producer_id = "%s"
checkpoint_hash = "%s"
`, fxSignedFrom, fxTaskSigFrom, fxTxContentRoot, len(prefix), hex.EncodeToString(sum[:]),
		fxEpochA, fx.a.Address(), fxEpochB, fx.b.Address(), fx.blocks[fxEpochB-1].Hash)
	if err := os.WriteFile(fx.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { chain.SetRC1120RulesHeight(0) })
	return fx
}

func (fx *fixture) sign(t *testing.T, blk *chain.Block) {
	t.Helper()
	switch {
	case blk.Height >= fxEpochB:
		signWith(t, blk, fx.b)
	case blk.Height >= fxEpochA:
		signWith(t, blk, fx.a)
	default:
		blk.Hash = chain.ComputeBlockHash(blk)
	}
}

// signWith hashes and signs blk as producer s (chain.SignBlock sets the
// producer ID, then the hash and signature again).
func signWith(t *testing.T, blk *chain.Block, s chain.BFTSigner) {
	t.Helper()
	blk.Hash = chain.ComputeBlockHash(blk)
	if err := chain.SignBlock(blk, s); err != nil {
		t.Fatal(err)
	}
}

func (fx *fixture) writeJournal(t *testing.T, path string, from, to int) {
	t.Helper()
	var buf bytes.Buffer
	for _, l := range fx.lines[from:to] {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// A fake feed: GET /api/v1/chain/blocks as the real handler serves it (from
// clamped to the tip, at most limit blocks).
// ---------------------------------------------------------------------------

type feed struct {
	mu       sync.Mutex
	lines    [][]byte
	tip      int
	requests int
	fail429  int // answer this many requests with 429 first
	override map[int][]byte
}

func (f *feed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if r.URL.Path != "/api/v1/chain/blocks" {
		http.NotFound(w, r)
		return
	}
	if f.fail429 > 0 {
		f.fail429--
		w.Header().Set("Retry-After", "7")
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	q := r.URL.Query()
	from, _ := strconv.Atoi(q.Get("from"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 64 {
		limit = 64
	}
	to := f.tip
	if from > to {
		from = to
	}
	if to-from+1 > limit {
		to = from + limit - 1
	}
	page := chainBlocksPage{Tip: uint64(f.tip), From: uint64(from), To: uint64(to), Blocks: []json.RawMessage{}}
	for h := from; h <= to; h++ {
		line := f.lines[h]
		if o, ok := f.override[h]; ok {
			line = o
		}
		page.Blocks = append(page.Blocks, json.RawMessage(line))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(page)
}

type fakeClock struct {
	t      time.Time
	sleeps []time.Duration
}

func (c *fakeClock) now() time.Time { return c.t }
func (c *fakeClock) sleep(d time.Duration) {
	c.sleeps = append(c.sleeps, d)
	c.t = c.t.Add(d)
}

func fetchWith(t *testing.T, fx *fixture, srv *httptest.Server, clk *fakeClock, out string, from uint64, prev string, perMinute float64) (int, string) {
	t.Helper()
	cons, err := loadConsensus(fx.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var logb, outb bytes.Buffer
	o := fetchOptions{cons: cons, out: out, state: out + ".state.json", from: from, prevHash: prev,
		baseURL: srv.URL + "/api/v1", perMinute: perMinute, limit: 4, maxFails: 10, userAgent: "test",
		client: srv.Client(), sleep: clk.sleep, now: clk.now, logw: &logb}
	code := o.run(&outb)
	return code, outb.String() + logb.String()
}

func readState(t *testing.T, path string) fetchState {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st fetchState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestFetch_VerifiesResumesAndConfirms(t *testing.T) {
	fx := buildFixture(t, 15, func(h uint64) []*mempool.Tx { return []*mempool.Tx{heartbeat(h)} })
	fd := &feed{lines: fx.lines, tip: 9}
	srv := httptest.NewServer(fd)
	defer srv.Close()
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	out := filepath.Join(fx.dir, "tail.ndjson")
	code, log := fetchWith(t, fx, srv, clk, out, 4, fx.blocks[3].Hash, 30)
	if code != 0 {
		t.Fatalf("code %d\n%s", code, log)
	}
	st := readState(t, out+".state.json")
	if st.Last != 9 || st.LastHash != fx.blocks[9].Hash || !st.Confirmed || st.Blocks != 6 || st.FeedTip != 9 {
		t.Fatalf("state %+v\n%s", st, log)
	}
	// The feed grows: a second run resumes after block 9.
	fd.mu.Lock()
	fd.tip = 14
	fd.mu.Unlock()
	if code, log = fetchWith(t, fx, srv, clk, out, 4, fx.blocks[3].Hash, 30); code != 0 {
		t.Fatalf("code %d\n%s", code, log)
	}
	if st = readState(t, out+".state.json"); !st.Resumed || st.ResumedAt != 10 || st.Last != 14 || st.Blocks != 5 {
		t.Fatalf("state %+v\n%s", st, log)
	}
	want := filepath.Join(fx.dir, "want.ndjson")
	fx.writeJournal(t, want, 4, 15)
	got, _ := os.ReadFile(out)
	wantb, _ := os.ReadFile(want)
	if !bytes.Equal(got, wantb) {
		t.Fatalf("fetched file differs from the chain:\n%s\nwant\n%s", got, wantb)
	}
	// A run stopped mid-write leaves a partial line: the next run cuts it.
	f, _ := os.OpenFile(out, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.Write(fx.lines[14][:40])
	f.Close()
	if code, log = fetchWith(t, fx, srv, clk, out, 4, fx.blocks[3].Hash, 30); code != 0 {
		t.Fatalf("code %d\n%s", code, log)
	}
	if got, _ = os.ReadFile(out); !bytes.Equal(got, wantb) {
		t.Fatalf("the partial line was not cut:\n%s", got)
	}
	// Paced: no two requests closer than 2 s (30 a minute).
	var total time.Duration
	for _, d := range clk.sleeps {
		total += d
	}
	if fd.requests < 8 || total < time.Duration(fd.requests-3)*2*time.Second {
		t.Fatalf("%d requests, slept %s: not paced", fd.requests, total)
	}
}

func TestFetch_RefusesWhatDoesNotVerify(t *testing.T) {
	fx := buildFixture(t, 10, func(h uint64) []*mempool.Tx { return []*mempool.Tx{heartbeat(h)} })
	// Block 7 tampered after signing (its hash no longer matches), then block
	// 7 re-signed by A in B's epoch (hash and link fine, wrong producer).
	tampered := *fx.blocks[7]
	tampered.StateRoot = "other"
	wrongProducer := &chain.Block{Height: 7, PrevHash: fx.blocks[6].Hash, Timestamp: fx.blocks[7].Timestamp, StateRoot: "root-7",
		Transactions: fx.blocks[7].Transactions}
	signWith(t, wrongProducer, fx.a)
	badSig := *fx.blocks[7]
	badSig.ProducerAuth.Signature = append([]byte(nil), fx.blocks[7].ProducerAuth.Signature...)
	badSig.ProducerAuth.Signature[10] ^= 1
	brokenLink := &chain.Block{Height: 7, PrevHash: fx.blocks[5].Hash, Timestamp: fx.blocks[7].Timestamp, StateRoot: "root-7"}
	signWith(t, brokenLink, fx.b)
	for name, blk := range map[string]*chain.Block{"hash": &tampered, "producer": wrongProducer, "signature": &badSig, "link": brokenLink} {
		t.Run(name, func(t *testing.T) {
			line, _ := json.Marshal(blk)
			fd := &feed{lines: fx.lines, tip: 9, override: map[int][]byte{7: line}}
			srv := httptest.NewServer(fd)
			defer srv.Close()
			out := filepath.Join(t.TempDir(), "tail.ndjson")
			code, log := fetchWith(t, fx, srv, &fakeClock{t: time.Unix(1_800_000_000, 0)}, out, 4, fx.blocks[3].Hash, 30)
			if code != 1 || !strings.Contains(log, "VERIFY FAILED") {
				t.Fatalf("code %d\n%s", code, log)
			}
			want := filepath.Join(t.TempDir(), "want.ndjson")
			fx.writeJournal(t, want, 4, 7)
			got, _ := os.ReadFile(out)
			wantb, _ := os.ReadFile(want)
			if !bytes.Equal(got, wantb) {
				t.Fatalf("wrote past the last verified block:\n%s", got)
			}
		})
	}
}

// The feed serves another block at the last height when fetch confirms it (a
// fork, or a feed that changed its mind): not confirmed, exit 1.
func TestFetch_ConfirmFailsOnAFork(t *testing.T) {
	fx := buildFixture(t, 10, func(h uint64) []*mempool.Tx { return []*mempool.Tx{heartbeat(h)} })
	fd := &feed{lines: fx.lines, tip: 9}
	srv := httptest.NewServer(fd)
	defer srv.Close()
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	out := filepath.Join(fx.dir, "tail.ndjson")
	if code, log := fetchWith(t, fx, srv, clk, out, 4, fx.blocks[3].Hash, 30); code != 0 {
		t.Fatalf("code %d\n%s", code, log)
	}
	other := &chain.Block{Height: 9, PrevHash: fx.blocks[8].Hash, Timestamp: fx.blocks[9].Timestamp, StateRoot: "fork"}
	signWith(t, other, fx.b)
	line, _ := json.Marshal(other)
	fd.mu.Lock()
	fd.override = map[int][]byte{9: line}
	fd.mu.Unlock()
	code, log := fetchWith(t, fx, srv, clk, out, 4, fx.blocks[3].Hash, 30)
	st := readState(t, out+".state.json")
	if code != 1 || st.Confirmed || st.FeedHashAt != other.Hash || st.LastHash != fx.blocks[9].Hash {
		t.Fatalf("code %d state %+v\n%s", code, st, log)
	}
}

func TestFetch_BacksOffOn429AndHonoursRetryAfter(t *testing.T) {
	fx := buildFixture(t, 8, func(h uint64) []*mempool.Tx { return []*mempool.Tx{heartbeat(h)} })
	fd := &feed{lines: fx.lines, tip: 7, fail429: 2}
	srv := httptest.NewServer(fd)
	defer srv.Close()
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	out := filepath.Join(fx.dir, "tail.ndjson")
	code, log := fetchWith(t, fx, srv, clk, out, 4, fx.blocks[3].Hash, 30)
	if code != 0 {
		t.Fatalf("code %d\n%s", code, log)
	}
	st := readState(t, out+".state.json")
	if st.RateLimited != 2 || st.Last != 7 {
		t.Fatalf("state %+v", st)
	}
	var long int
	for _, d := range clk.sleeps {
		if d >= 60*time.Second {
			long++
		}
	}
	if long < 2 {
		t.Fatalf("no back-off after 429: sleeps %v", clk.sleeps)
	}
	if !strings.Contains(log, "status 429") {
		t.Fatal(log)
	}
}

func TestFetch_RefusesPlainHTTPAwayFromLoopback(t *testing.T) {
	for raw, ok := range map[string]bool{"https://api.qsdm.tech/api/v1": true, "http://127.0.0.1:9/api/v1": true,
		"http://localhost:9/api/v1": true, "http://api.qsdm.tech/api/v1": false, "ftp://x/": false} {
		if err := checkFeedURL(raw); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if d := parseRetryAfter("120", time.Now()); d != 2*time.Minute {
		t.Fatal(d)
	}
	if d := parseRetryAfter("100000", time.Now()); d != 30*time.Minute {
		t.Fatal(d)
	}
}

// ---------------------------------------------------------------------------
// check
// ---------------------------------------------------------------------------

// ruleFixture: a chain with one instance of each finding.
func ruleFixture(t *testing.T) (*fixture, map[string]*mempool.Tx) {
	t.Helper()
	ws, other := newSigner(t), newSigner(t)
	named := map[string]*mempool.Tx{}
	fx := buildFixture(t, 12, func(h uint64) []*mempool.Tx {
		out := []*mempool.Tx{heartbeat(h)}
		add := func(name string, tx *mempool.Tx) {
			named[name] = tx
			out = append(out, tx)
		}
		switch h {
		case 1: // a d7-era reward sent as a plain transfer: R1 and R0
			add("d7", funderTx("solo-reward-1", "m", 1.5, ""))
		case 2:
			add("reward", funderTx("r2", "m", 1, chain.MiningRewardContractID))
		case 3: // an unsigned task action below the task signature height: R3 only
			add("unsigned-task", taskTx(t, nil, "alice", chain.TaskAction{ID: "t3", TaskID: "t", Action: "stake", Amount: 1, Nonce: 1, Timestamp: "x"}, 0))
		case 4: // a signed task action with a gas limit: two candidate clauses
			add("gas-task", taskTx(t, ws, "", chain.TaskAction{ID: "t4", TaskID: "t", Action: "stake", Amount: 1, Nonce: 1, Timestamp: "x"}, 5))
		case 5: // a good wallet transfer and a tampered one
			add("wallet", walletTx(t, ws, "w5", 0))
			bad := walletTx(t, other, "w5b", 0)
			bad.Amount = 4
			add("wallet-bad", bad)
		case 6: // a plain transfer between users: R0
			add("plain", &mempool.Tx{ID: "p6", Sender: "alice", Recipient: "bob", Amount: 2})
		case 7: // a reward above the schedule: R2
			add("over", funderTx("r7", "m", chain.ScheduledRewardCell(7)*2, chain.MiningRewardContractID))
		case 9: // a pooled settlement source in a signed task action
			add("pooled", taskTx(t, ws, "", chain.TaskAction{ID: "t9", TaskID: "qsdm-edge-worker", Action: "submit", Nonce: 2,
				Payload: `{"source":" QSDM-Edge-Relay-v2 ","round":1}`, Timestamp: "x"}, 0))
		case 10: // a task action signed by one key and claiming another sender
			forged := taskTx(t, other, "", chain.TaskAction{ID: "t10", TaskID: "t", Action: "stake", Amount: 1, Nonce: 1, Timestamp: "x"}, 0)
			forged.PublicKey = hex.EncodeToString(ws.GetPublicKey())
			add("forged-task", forged)
		}
		return out
	})
	return fx, named
}

func checkRun(t *testing.T, args ...string) (int, string, *report) {
	t.Helper()
	jsonOut := filepath.Join(t.TempDir(), "report.json")
	var out, errb bytes.Buffer
	code := run(append([]string{args[0], "-json", jsonOut}, args[1:]...), &out, &errb)
	var rep report
	if data, err := os.ReadFile(jsonOut); err == nil {
		if err := json.Unmarshal(data, &rep); err != nil {
			t.Fatal(err)
		}
	}
	return code, out.String() + errb.String(), &rep
}

func ruleOf(rep *report, name string) *ruleStat {
	for _, r := range rep.Rules {
		if r.Rule == name {
			return r
		}
	}
	return nil
}

func famOf(rep *report, name string) *famStat {
	for _, f := range rep.Families {
		if f.Family == name {
			return f
		}
	}
	return nil
}

func TestCheck_RulesFamiliesAndJournal(t *testing.T) {
	fx, named := ruleFixture(t)
	// Two files, as the real run reads them (the snapshot journal, then the tail).
	head, tail := filepath.Join(fx.dir, "head.ndjson"), filepath.Join(fx.dir, "tail.ndjson")
	fx.writeJournal(t, head, 0, 8)
	fx.writeJournal(t, tail, 8, 12)
	code, out, rep := checkRun(t, "check", "-config", fx.cfg, "-workers", "3", "-bands", "3,6",
		"-expect", "11:"+fx.blocks[11].Hash, "-expect", "5:"+fx.blocks[5].Hash, head, tail)
	if code != 1 { // the tampered wallet transfer fails its signature
		t.Fatalf("code %d\n%s", code, out)
	}
	j := rep.Journal
	if j.Blocks != 12 || !j.FromGenesis || j.TipHeight != 11 || j.TipHash != fx.blocks[11].Hash ||
		j.LinkErrors+j.HashErrors+j.AuthErrors != 0 || j.Signed != 9 || j.Unsigned != 3 || !strings.HasPrefix(j.Prefix, "ok") {
		t.Fatalf("journal %+v\n%s", j, out)
	}
	if len(j.Producers) != 2 || j.Producers[0].Blocks != 3 || j.Producers[1].Blocks != 6 || len(j.Expect) != 2 {
		t.Fatalf("producers %+v expect %v", j.Producers, j.Expect)
	}
	want := map[string][3]uint64{ // blocks, txs, clean_from
		chain.RC1120RuleIssuance:      {2, 2, 8},
		chain.RC1120RuleFamily:        {2, 2, 7},
		chain.RC1120RuleTaskSignature: {1, 1, 4},
		chain.RC1120RuleShape:         {0, 0, 1},
		"candidate_task_gas":          {1, 1, 5},
		"candidate_gas":               {1, 1, 5},
		"candidate_task_recipient":    {0, 0, 1},
	}
	for name, w := range want {
		r := ruleOf(rep, name)
		if r == nil || r.Blocks != w[0] || r.Txs != w[1] || r.CleanFrom != w[2] {
			t.Errorf("%s: %+v, want blocks/txs/clean_from %v", name, r, w)
		}
	}
	if r := ruleOf(rep, chain.RC1120RuleFamily); r.First.Height != 1 || r.First.TxID != "solo-reward-1" ||
		r.Last.Height != 6 || r.Last.TxID != "p6" || r.ByBand[0] != 1 || r.ByBand[2] != 1 {
		t.Errorf("R0 examples %+v %+v %v", r.First, r.Last, r.ByBand)
	}
	if r := ruleOf(rep, chain.RC1120RuleIssuance); r.Last.TxID != "r7" {
		t.Errorf("issuance last %+v", r.Last)
	}
	if rep.CleanFrom != 8 || rep.Issuance.R1Blocks != 1 || rep.Issuance.R1Last != 1 || rep.Issuance.R2Blocks != 1 || rep.Issuance.R2Last != 7 {
		t.Errorf("clean_from %d issuance %+v", rep.CleanFrom, rep.Issuance)
	}
	if f := famOf(rep, famWallet); f.Txs != 2 || f.Verified != 1 || f.Failed != 1 || f.First.TxID != "w5b" {
		t.Errorf("wallet %+v", f)
	}
	if f := famOf(rep, famTask); f.Txs != 4 || f.Verified != 2 || f.Unsigned != 1 || f.Failed != 1 || f.First.TxID != "t10" {
		t.Errorf("task %+v", f)
	}
	if f := famOf(rep, famHeartbeat); f.Txs != 12 || f.Failed != 0 {
		t.Errorf("heartbeat %+v", f)
	}
	if f := famOf(rep, famPlain); f.Txs != 2 {
		t.Errorf("plain %+v", f)
	}
	if rep.Pooled.Settlements != 1 || rep.Pooled.Mentions != 1 || rep.Pooled.Examples[0].TxID != named["pooled"].ID {
		t.Errorf("pooled %+v", rep.Pooled)
	}
	if len(rep.Failures) != 2 || !strings.Contains(rep.Failures[0], "signature: block 5 tx 2 (wallet_transfer)") ||
		!strings.Contains(rep.Failures[1], "signature: block 10 tx 1 (task_action)") {
		t.Errorf("failures %v", rep.Failures)
	}
	for _, s := range []string{"RC1120-SCAN CHECK NOT CLEAN", "tx_family", "clean_from 7", "first: block 1 tx 1 \"solo-reward-1\""} {
		if !strings.Contains(out, s) {
			t.Errorf("summary lacks %q:\n%s", s, out)
		}
	}
	// -clean-by below the measured clean_from fails too; at it, only the signature does.
	if _, _, rep = checkRun(t, "check", "-config", fx.cfg, "-clean-by", "7", head, tail); len(rep.Failures) != 3 {
		t.Errorf("clean-by 7: %v", rep.Failures)
	}
}

func TestCheck_JournalFindings(t *testing.T) {
	fx := buildFixture(t, 10, func(h uint64) []*mempool.Tx { return []*mempool.Tx{heartbeat(h)} })
	write := func(lines [][]byte, final bool) string {
		p := filepath.Join(t.TempDir(), "j.ndjson")
		data := bytes.Join(lines, []byte("\n"))
		if final {
			data = append(data, '\n')
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	clone := func() [][]byte { return append([][]byte(nil), fx.lines...) }
	gap := clone()
	gap = append(gap[:6], gap[7:]...)
	tampered := *fx.blocks[4]
	tampered.StateRoot = "x"
	hashLine, _ := json.Marshal(&tampered)
	hashBad := clone()
	hashBad[4] = hashLine
	wrong := &chain.Block{Height: 8, PrevHash: fx.blocks[7].Hash, Timestamp: fx.blocks[8].Timestamp, StateRoot: "root-8",
		Transactions: fx.blocks[8].Transactions}
	signWith(t, wrong, fx.a)
	wrongLine, _ := json.Marshal(wrong)
	authBad := clone()
	authBad[8] = wrongLine
	// Height 7 linked to block 5 (its prev_hash is 5's hash): only the height
	// is wrong, and it ends the journal.
	skip := &chain.Block{Height: 7, PrevHash: fx.blocks[5].Hash, Timestamp: fx.blocks[7].Timestamp, StateRoot: "root-7"}
	signWith(t, skip, fx.b)
	skipLine, _ := json.Marshal(skip)
	heightSkip := append(clone()[:6], skipLine)
	cases := []struct {
		name  string
		path  string
		extra []string
		want  string
	}{
		{"clean", write(fx.lines, true), nil, ""},
		{"gap", write(gap, true), nil, "1 link"},
		{"height-skip", write(heightSkip, true), nil, "1 link"},
		{"hash", write(hashBad, true), nil, "1 hash"},
		{"producer", write(authBad, true), nil, "1 schedule/signature"},
		{"newline", write(fx.lines, false), nil, "does not end with a newline"},
		{"expect", write(fx.lines, true), []string{"-expect", "3:" + strings.Repeat("ab", 32)}, "expected hash at 3"},
		{"expect-missing", write(fx.lines, true), []string{"-expect", "30:" + strings.Repeat("ab", 32)}, "has no block 30"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"check", "-config", fx.cfg}, tc.extra...)
			code, out, rep := checkRun(t, append(args, tc.path)...)
			if tc.want == "" {
				if code != 0 || rep.Verdict != "CLEAN" {
					t.Fatalf("code %d\n%s", code, out)
				}
				return
			}
			if code != 1 || !strings.Contains(strings.Join(rep.Failures, "\n"), tc.want) {
				t.Fatalf("code %d failures %v\n%s", code, rep.Failures, out)
			}
		})
	}
	// The immutable prefix must be the journal's own first bytes.
	alt := clone()
	alt[1] = append([]byte(nil), alt[1]...)
	alt[1] = bytes.Replace(alt[1], []byte(`"height":1`), []byte(`"height":1 `), 1)
	if code, out, rep := checkRun(t, "check", "-config", fx.cfg, write(alt, true)); code != 1 || !strings.Contains(rep.Journal.Prefix, "FAILED") {
		t.Fatalf("prefix: code %d %s\n%s", code, rep.Journal.Prefix, out)
	}
	// A line that does not decode stops the read (exit 2); an empty journal is refused.
	broken := clone()
	broken[3] = []byte(`{"height":`)
	if code, _, _ := checkRun(t, "check", "-config", fx.cfg, write(broken, true)); code != 2 {
		t.Fatalf("broken line: code %d", code)
	}
	if code, _, _ := checkRun(t, "check", "-config", fx.cfg, write(nil, false)); code != 1 {
		t.Fatalf("empty journal: code %d", code)
	}
}

// ---------------------------------------------------------------------------
// tasks
// ---------------------------------------------------------------------------

func taskFixture(t *testing.T, withError bool) *fixture {
	t.Helper()
	act := func(id, sender, action string, amount float64, nonce uint64) *mempool.Tx {
		return taskTx(t, nil, sender, chain.TaskAction{ID: id, TaskID: "t", Action: action, Amount: amount, Nonce: nonce, Timestamp: "x"}, 0)
	}
	return buildFixture(t, 12, func(h uint64) []*mempool.Tx {
		out := []*mempool.Tx{heartbeat(h)}
		switch h {
		case 3:
			out = append(out, act("a1", "alice", "stake", 5, 1))
		case 4:
			out = append(out, act("a1", "alice", "stake", 5, 1)) // duplicate action ID
		case 5:
			out = append(out, act("b1", "bob", "start", 0, 1)) // start without stake
		case 6:
			out = append(out, act("a2", "alice", "stake", 1, 1)) // used nonce
		case 9:
			out = append(out, act("a3", "alice", "start", 0, 2))
		case 10:
			out = append(out, act("c1", "carol", "stake", 2, 1))
		case 11: // no task ID: the boot replay stops on it (a node refuses to boot)
			if !withError {
				break
			}
			out = append(out, taskTx(t, nil, "dave", chain.TaskAction{ID: "d1", Action: "stake", Amount: 1, Nonce: 1, Timestamp: "x"}, 0))
		}
		return out
	})
}

func TestTasks_BootReplaySkipsSizesAndGuardBases(t *testing.T) {
	fx := taskFixture(t, true)
	code, out, rep := checkRun(t, "check", "-config", fx.cfg, "-tasks", "-bands", "5,9", fx.journal)
	tr := rep.Tasks
	if tr == nil || tr.TaskTxs != 7 || tr.Applied != 3 || tr.SkipsTotal != 3 || tr.Errors != 1 || len(tr.ErrorExamples) != 1 ||
		!strings.Contains(strings.Join(rep.Failures, "\n"), "boot replay: 1 task and 0 recovery-capsule transactions do not replay") ||
		tr.Skips["duplicate_action_id"] != 1 || tr.Skips["start_without_stake"] != 1 || tr.Skips["nonce_replay"] != 1 {
		t.Fatalf("tasks %+v\n%s", tr, out)
	}
	if tr.SkipsByBand[0] != 1 || tr.SkipsByBand[1] != 2 || tr.SkipsByBand[2] != 0 || tr.FirstSkip.Height != 4 || tr.LastSkip.Height != 6 {
		t.Fatalf("skip bands %v first %+v last %+v", tr.SkipsByBand, tr.FirstSkip, tr.LastSkip)
	}
	if tr.ActionIDs != 3 || tr.Senders != 2 || tr.Tasks != 1 || tr.RecoveryIDs != 0 {
		t.Fatalf("sizes %+v", tr)
	}
	// Guard bases: block 0 (a multiple of 8,640) and the tip; the tip's is
	// the hash of the maps a fresh rebuild holds.
	if len(tr.GuardLines) != 2 || tr.GuardLines[0].Height != 0 || tr.GuardLines[1].Height != 11 {
		t.Fatalf("guard lines %v", tr.GuardLines)
	}
	ref := chain.NewTaskStateStore()
	for _, b := range fx.blocks {
		for _, tx := range b.Transactions {
			if tx.ContractID == chain.TaskContractID {
				_ = ref.ApplyHistoricalTx(tx, b.Height)
			}
		}
	}
	if tr.GuardLines[1].Tasks != ref.GuardBase() || tr.TaskStateRoot != ref.StateRoot() || tr.GuardLines[0].Tasks == tr.GuardLines[1].Tasks {
		t.Fatalf("guard base %s, reference %s", tr.GuardLines[1].Tasks, ref.GuardBase())
	}
	if code != 1 {
		t.Fatalf("a replay error must fail the check: code %d", code)
	}
}

func TestTasks_GuardLogFromATestHeight(t *testing.T) {
	fx := taskFixture(t, false)
	// From 7: no skip at or above it; the log begins from the maps after block 6.
	code, out, rep := checkRun(t, "tasks", "-config", fx.cfg, "-guard-from", "7", fx.journal)
	tr := rep.Tasks
	if code != 0 || tr.SkipsFromGuard != 0 || tr.NotedTasks != 2 || tr.BaseBefore == nil || tr.BaseBefore.Height != 6 || tr.LogAtTip == nil {
		t.Fatalf("code %d tasks %+v\n%s", code, tr, out)
	}
	// The base is the maps after block 6: a rebuild of blocks 0..6.
	ref := chain.NewTaskStateStore()
	for _, b := range fx.blocks[:7] {
		for _, tx := range b.Transactions {
			if tx.ContractID == chain.TaskContractID {
				_ = ref.ApplyHistoricalTx(tx, b.Height)
			}
		}
	}
	if tr.BaseBefore.Tasks != ref.GuardBase() {
		t.Fatalf("base before %s, rebuild %s", tr.BaseBefore.Tasks, ref.GuardBase())
	}
	if tr.LogAtTip.Tasks == tr.BaseBefore.Tasks || tr.LogAtTip.Tasks == tr.GuardLines[len(tr.GuardLines)-1].Tasks {
		t.Fatalf("the log is not a log: %+v", tr)
	}
	// From 5: the skips at 5 and 6 are inside the logged range: refused.
	code, out, rep = checkRun(t, "tasks", "-config", fx.cfg, "-guard-from", "5", fx.journal)
	if code != 1 || rep.Tasks.SkipsFromGuard != 2 || !strings.Contains(strings.Join(rep.Failures, "\n"), "were skipped") {
		t.Fatalf("code %d %+v\n%s", code, rep.Tasks, out)
	}
	// The same log again from the same height: deterministic.
	_, _, rep2 := checkRun(t, "tasks", "-config", fx.cfg, "-guard-from", "7", fx.journal)
	if rep2.Tasks.LogAtTip.Tasks != tr.LogAtTip.Tasks {
		t.Fatal("guard log differs between two runs")
	}
	if code, _, _ := checkRun(t, "tasks", "-config", fx.cfg, fx.journal); code != 2 {
		t.Fatal("tasks without -guard-from accepted")
	}
}

// ---------------------------------------------------------------------------
// The wallet verifier against the applier.
// ---------------------------------------------------------------------------

func TestWalletVerifyMatchesApply(t *testing.T) {
	ws, other := newSigner(t), newSigner(t)
	base := func() *mempool.Tx { return walletTx(t, ws, "w1", 0) }
	cases := map[string]func() *mempool.Tx{
		"valid":  base,
		"amount": func() *mempool.Tx { tx := base(); tx.Amount++; return tx },
		"nonce":  func() *mempool.Tx { tx := base(); tx.Nonce++; return tx },
		"unknown-field": func() *mempool.Tx {
			tx := base()
			tx.Payload = append(bytes.TrimSuffix(tx.Payload, []byte("}")), []byte(`,"extra":1}`)...)
			return tx
		},
		"trailing": func() *mempool.Tx { tx := base(); tx.Payload = append(tx.Payload, []byte(` {}`)...); return tx },
		"other-key": func() *mempool.Tx {
			tx, o := base(), walletTx(t, other, "w1", 0)
			tx.PublicKey, tx.Signature = o.PublicKey, o.Signature
			return tx
		},
		"sig-bit": func() *mempool.Tx {
			tx := base()
			var env wallet.TransactionData
			_ = json.Unmarshal(tx.Payload, &env)
			b := []byte(env.Signature)
			if b[0] == 'a' {
				b[0] = 'b'
			} else {
				b[0] = 'a'
			}
			env.Signature = string(b)
			tx.Signature = env.Signature
			tx.Payload, _ = json.Marshal(env)
			return tx
		},
		"contract": func() *mempool.Tx { tx := base(); tx.ContractID = "qsdm/other"; return tx },
	}
	for name, mk := range cases {
		tx := mk()
		accounts := chain.NewAccountStore()
		accounts.Credit(tx.Sender, 100)
		applyErr := chain.ApplyWalletTransferTx(accounts, tx)
		verifyErr := verifyWalletTransfer(tx)
		if (applyErr == nil) != (verifyErr == nil) {
			t.Errorf("%s: apply %v, verify %v", name, applyErr, verifyErr)
		}
		if name == "valid" && verifyErr != nil {
			t.Errorf("valid: %v", verifyErr)
		}
	}
}

func TestRunUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(nil, &out, &errb); code != 2 {
		t.Fatal(code)
	}
	if code := run([]string{"nope"}, &out, &errb); code != 2 {
		t.Fatal(code)
	}
	if code := run([]string{"check", "-config", "missing.toml", "x"}, &out, &errb); code != 2 {
		t.Fatal(code)
	}
	if code := run([]string{"fetch", "-out", "x", "-per-minute", "500"}, &out, &errb); code != 2 {
		t.Fatal(code)
	}
}
