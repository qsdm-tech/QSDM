package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// check: one or more NDJSON journals read in order as one chain. For every
// block: the journal checks (contiguous heights from the first block, the
// prev_hash chain, chain.ComputeBlockHash, the producer schedule and signature
// with chain.ValidateTransitionBlock), the stateless rc1120 rules forced active
// (chain.EvaluateRC1120Rules, the function shadow mode runs, from height 1),
// the re-verification of every signed family transaction with the follower's
// verifiers, and the pooled Relay settlements. With -tasks it also rebuilds
// the task and wallet-recovery state through the boot path (ApplyHistoricalTx,
// as cmd/qsdm replayTaskStateFromBlocksCounted) and reports its skips, map
// sizes and replay-guard bases. Read-only: it writes only -json.
//
// tasks: the boot-path rebuild alone, with the rc1120 rules height set to
// -guard-from so that the replay-guard logs (task_guards.go) begin there: it
// reports their bases at -guard-from - 1 and the logs at the tip.

const guardLineEvery = 8640 // chain rc1120GuardLogEvery: shadow mode logs the guard bases this often

type checkOptions struct {
	cons        *scanConsensus
	files       []string
	expect      map[uint64]string
	mode        string // "check" or "tasks"
	tasks       bool
	guardFrom   uint64
	jsonOut     string
	workers     int
	bands       []uint64
	cleanBy     uint64
	maxExamples int
	logw        io.Writer
}

func runCheck(args []string, mode string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "the node's core.toml (consensus settings and producer schedule)")
	jsonOut := fs.String("json", "", "write the full report here (JSON)")
	workers := fs.Int("workers", runtime.NumCPU(), "decode and verify on this many goroutines")
	bands := fs.String("bands", "482566,625000,659977,725019,880377", "height band edges for the per-band counts")
	maxEx := fs.Int("examples", 20, "journal findings kept as examples")
	var expect expectFlag
	fs.Var(&expect, "expect", "HEIGHT:HASH that the journal must hold (repeatable)")
	tasks := fs.Bool("tasks", false, "check: also rebuild the task and recovery-capsule state through the boot path")
	cleanBy := fs.Uint64("clean-by", 0, "check: fail unless every rule is clean from this height or below (0: report only)")
	guardFrom := fs.Uint64("guard-from", 0, "tasks: the rc1120 rules height the replay-guard logs begin at (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprintf(stderr, "%s: name one or more NDJSON journals, in chain order\n", mode)
		return 2
	}
	if mode == "tasks" && *guardFrom == 0 {
		fmt.Fprintln(stderr, "tasks: -guard-from is required (the test height the guard logs begin at)")
		return 2
	}
	edges, err := parseBands(*bands)
	if err != nil {
		fmt.Fprintf(stderr, "%s: -bands: %v\n", mode, err)
		return 2
	}
	cons, err := loadConsensus(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", mode, err)
		return 2
	}
	o := checkOptions{cons: cons, files: fs.Args(), expect: expect.m, mode: mode, tasks: *tasks || mode == "tasks",
		guardFrom: *guardFrom, jsonOut: *jsonOut, workers: *workers, bands: edges, cleanBy: *cleanBy,
		maxExamples: *maxEx, logw: stderr}
	if o.workers < 1 {
		o.workers = 1
	}
	if mode == "tasks" {
		chain.SetRC1120RulesHeight(*guardFrom)
	} else if chain.RC1120RulesHeight() != 0 {
		// The scan evaluates the rules itself; a configured height would also
		// change how the family verifiers treat blocks at or above it.
		fmt.Fprintf(stderr, "check: the config sets rc1120_rules_activation_height %d; the check runs with it as set\n", chain.RC1120RulesHeight())
	}
	rep, code := o.run()
	o.printSummary(stdout, rep)
	if o.jsonOut != "" {
		data, err := json.MarshalIndent(rep, "", "  ")
		if err == nil {
			err = os.WriteFile(o.jsonOut, append(data, '\n'), 0o644)
		}
		if err != nil {
			fmt.Fprintf(stderr, "%s: write %s: %v\n", mode, o.jsonOut, err)
			if code == 0 {
				code = 2
			}
		}
	}
	return code
}

// expectFlag is a repeatable HEIGHT:HASH flag.
type expectFlag struct{ m map[uint64]string }

func (e *expectFlag) String() string { return "" }

func (e *expectFlag) Set(v string) error {
	h, hash, ok := strings.Cut(v, ":")
	n, err := strconv.ParseUint(strings.TrimSpace(h), 10, 64)
	hash = strings.ToLower(strings.TrimSpace(hash))
	if !ok || err != nil || len(hash) != 64 {
		return fmt.Errorf("want HEIGHT:HASH (64 hex), got %q", v)
	}
	if e.m == nil {
		e.m = map[uint64]string{}
	}
	e.m[n] = hash
	return nil
}

func parseBands(s string) ([]uint64, error) {
	var out []uint64
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return nil, err
		}
		if len(out) > 0 && v <= out[len(out)-1] {
			return nil, errors.New("edges must increase")
		}
		out = append(out, v)
	}
	return out, nil
}

// bandOf returns the index of the band holding h (edges e: [0,e0), [e0,e1), ...).
func bandOf(edges []uint64, h uint64) int {
	return sort.Search(len(edges), func(i int) bool { return edges[i] > h })
}

func bandNames(edges []uint64) []string {
	var out []string
	lo := uint64(0)
	for _, e := range edges {
		out = append(out, fmt.Sprintf("%d-%d", lo, e-1))
		lo = e
	}
	return append(out, fmt.Sprintf("%d-", lo))
}

// ---------------------------------------------------------------------------
// Report
// ---------------------------------------------------------------------------

type report struct {
	Format    string        `json:"format"`
	Mode      string        `json:"mode"`
	Started   string        `json:"started"`
	Seconds   float64       `json:"seconds"`
	Settings  []string      `json:"settings"`
	Bands     []string      `json:"bands"`
	Files     []*fileReport `json:"files"`
	Journal   journalReport `json:"journal"`
	Rules     []*ruleStat   `json:"rules,omitempty"`
	CleanFrom uint64        `json:"rules_clean_from,omitempty"`
	Issuance  *issuanceInfo `json:"issuance,omitempty"`
	Families  []*famStat    `json:"families,omitempty"`
	Pooled    *pooledInfo   `json:"pooled_settlements,omitempty"`
	Tasks     *taskReport   `json:"tasks,omitempty"`
	Failures  []string      `json:"failures"`
	Verdict   string        `json:"verdict"`
}

type fileReport struct {
	Path         string `json:"path"`
	Bytes        int64  `json:"bytes"`
	Blocks       uint64 `json:"blocks"`
	First        uint64 `json:"first_height"`
	Last         uint64 `json:"last_height"`
	FinalNewline bool   `json:"final_newline"`
}

type journalReport struct {
	Blocks       uint64           `json:"blocks"`
	FirstHeight  uint64           `json:"first_height"`
	FromGenesis  bool             `json:"from_genesis"`
	TipHeight    uint64           `json:"tip_height"`
	TipHash      string           `json:"tip_hash"`
	Transactions uint64           `json:"transactions"`
	LinkErrors   uint64           `json:"link_errors"`
	HashErrors   uint64           `json:"hash_errors"`
	AuthErrors   uint64           `json:"schedule_or_signature_errors"`
	Examples     []string         `json:"examples,omitempty"`
	Signed       uint64           `json:"signed_blocks"`
	Unsigned     uint64           `json:"unsigned_blocks"`
	LastUnsigned uint64           `json:"last_unsigned_height,omitempty"`
	Producers    []*producerCount `json:"producers,omitempty"`
	Prefix       string           `json:"immutable_prefix"`
	Expect       []string         `json:"expect,omitempty"`
	DecodeError  string           `json:"decode_error,omitempty"`
}

type producerCount struct {
	ProducerID string `json:"producer_id"`
	Blocks     uint64 `json:"blocks"`
	First      uint64 `json:"first_height"`
	Last       uint64 `json:"last_height"`
}

type example struct {
	Height    uint64   `json:"height"`
	TxIndex   int      `json:"tx_index"` // -1: the block as a whole
	TxID      string   `json:"tx_id,omitempty"`
	Contract  string   `json:"contract,omitempty"`
	Sender    string   `json:"sender,omitempty"`
	Recipient string   `json:"recipient,omitempty"`
	Amount    string   `json:"amount,omitempty"`
	Fee       string   `json:"fee,omitempty"`
	GasLimit  int64    `json:"gas_limit,omitempty"`
	Signed    bool     `json:"signed,omitempty"`
	Rules     []string `json:"rules,omitempty"`
	Reason    string   `json:"reason"`
}

func txExample(h uint64, i int, tx *mempool.Tx, rules []string, reason string) *example {
	ex := &example{Height: h, TxIndex: i, Rules: rules, Reason: reason}
	if tx != nil {
		ex.TxID, ex.Contract, ex.Sender, ex.Recipient = tx.ID, tx.ContractID, tx.Sender, tx.Recipient
		ex.Amount, ex.Fee = strconv.FormatFloat(tx.Amount, 'g', -1, 64), strconv.FormatFloat(tx.Fee, 'g', -1, 64)
		ex.GasLimit, ex.Signed = tx.GasLimit, tx.Signature != "" && tx.PublicKey != ""
	}
	return ex
}

func (e *example) String() string {
	if e == nil {
		return "-"
	}
	if e.TxIndex < 0 {
		return fmt.Sprintf("block %d: %s", e.Height, e.Reason)
	}
	return fmt.Sprintf("block %d tx %d %q contract %q sender %.16s recipient %.16s amount %s fee %s gas %d signed %v [%s]: %s",
		e.Height, e.TxIndex, e.TxID, e.Contract, e.Sender, e.Recipient, e.Amount, e.Fee, e.GasLimit, e.Signed,
		strings.Join(e.Rules, ","), e.Reason)
}

// ruleStat is one rc1120 rule (or R4 candidate clause) over the journal.
type ruleStat struct {
	Rule      string   `json:"rule"`
	Blocks    uint64   `json:"blocks_refused"`
	Txs       uint64   `json:"txs_refused"`
	ByBand    []uint64 `json:"blocks_refused_by_band"`
	First     *example `json:"first,omitempty"`
	Last      *example `json:"last,omitempty"`
	LastBlock uint64   `json:"last_refused_block,omitempty"`
	// CleanFrom is the lowest height from which no block of the journal is
	// refused by this rule: one above the last refused block (1 if none).
	CleanFrom uint64 `json:"clean_from"`
}

type issuanceInfo struct {
	R1Blocks      uint64   `json:"r1_shape_blocks"`
	R1Last        uint64   `json:"r1_last,omitempty"`
	R2Blocks      uint64   `json:"r2_amount_blocks"`
	R2Last        uint64   `json:"r2_last,omitempty"`
	R2First       *example `json:"r2_first,omitempty"`
	MaxRatio      float64  `json:"max_funder_sum_over_schedule"`
	MaxRatioAt    uint64   `json:"max_ratio_height"`
	MaxRatioAbove uint64   `json:"max_ratio_from_height"`
	MaxRatioLate  float64  `json:"max_ratio_from"`
	MaxRatioLateH uint64   `json:"max_ratio_from_at"`
}

type famStat struct {
	Family   string   `json:"family"`
	Txs      uint64   `json:"txs"`
	Verified uint64   `json:"verified"`
	Unsigned uint64   `json:"unsigned_allowed"`
	Failed   uint64   `json:"failed"`
	ByBand   []uint64 `json:"txs_by_band"`
	FirstAt  uint64   `json:"first_height,omitempty"`
	LastAt   uint64   `json:"last_height,omitempty"`
	First    *example `json:"first_failure,omitempty"`
	Last     *example `json:"last_failure,omitempty"`
	LastUns  uint64   `json:"last_unsigned_height,omitempty"`
}

type pooledInfo struct {
	Settlements uint64     `json:"task_actions_with_pooled_source"`
	Mentions    uint64     `json:"txs_mentioning_the_source"`
	Examples    []*example `json:"examples,omitempty"`
}

// ---------------------------------------------------------------------------
// The pipeline: read lines in order, decode and verify on workers, collect in
// order.
// ---------------------------------------------------------------------------

type lineJob struct {
	seq  uint64
	file int
	raw  []byte
}

type txRules struct {
	idx   int
	rules []string
	err   error
}

type famHit struct {
	idx     int
	fam     string
	verdict sigVerdict
	err     error
}

type blockEval struct {
	seq       uint64
	file      int
	blk       *chain.Block
	decodeErr error
	auth      blockAuth
	broken    []string
	firstErr  error
	funderSum float64
	txRules   []txRules
	fams      []famHit
	pooled    []int
	mentions  int
}

func (o *checkOptions) evaluate(j lineJob) *blockEval {
	ev := &blockEval{seq: j.seq, file: j.file}
	blk, err := decodeBlock(j.raw)
	if err != nil {
		ev.decodeErr = err
		return ev
	}
	ev.blk = blk
	if o.mode == "tasks" {
		return ev
	}
	ev.auth = authenticate(o.cons.epochs, blk)
	if blk.Height >= 1 {
		ev.broken, ev.firstErr = chain.EvaluateRC1120Rules(blk)
		for _, tx := range blk.Transactions {
			if tx != nil && tx.Sender == chain.MiningRewardFunderAddress {
				ev.funderSum += tx.Amount
			}
		}
		if len(ev.broken) > 0 {
			// Attribute the refusal to transactions: each one alone, as a
			// one-transaction block (the transaction rules are per
			// transaction; the issuance rule's sum is the block's).
			for i, tx := range blk.Transactions {
				one := &chain.Block{Height: blk.Height, Transactions: []*mempool.Tx{tx}}
				if r, e := chain.EvaluateRC1120Rules(one); len(r) > 0 {
					ev.txRules = append(ev.txRules, txRules{idx: i, rules: r, err: e})
				}
			}
		}
	}
	for i, tx := range blk.Transactions {
		fam := familyOf(tx)
		v, err := verifyFamily(fam, tx, blk.Height)
		ev.fams = append(ev.fams, famHit{idx: i, fam: fam, verdict: v, err: err})
		if s, m := pooledSettlement(tx); s || m {
			if s {
				ev.pooled = append(ev.pooled, i)
			}
			if m {
				ev.mentions++
			}
		}
	}
	return ev
}

// collector is the in-order half: everything that depends on block order.
type collector struct {
	o        *checkOptions
	rep      *report
	prev     *chain.Block // height and hash of the last block
	rules    map[string]*ruleStat
	fams     map[string]*famStat
	prods    map[string]*producerCount
	expected map[uint64]bool
	issu     *issuanceInfo
	pooled   *pooledInfo
	tr       *taskReplay
	failed   bool
	lastLog  time.Time
	started  time.Time
}

func (o *checkOptions) run() (*report, int) {
	start := time.Now()
	rep := &report{Format: "qsdm-rc1120-scan/v1", Mode: o.mode, Started: start.UTC().Format(time.RFC3339),
		Settings: settingsLines(o.cons), Bands: bandNames(o.bands), Journal: journalReport{Prefix: "not checked"}}
	c := &collector{o: o, rep: rep, rules: map[string]*ruleStat{}, fams: map[string]*famStat{},
		prods: map[string]*producerCount{}, expected: map[uint64]bool{}, started: start, lastLog: start}
	if o.mode == "check" {
		for _, name := range chain.RC1120RuleNames() {
			c.rules[name] = &ruleStat{Rule: name, ByBand: make([]uint64, len(o.bands)+1)}
		}
		for _, f := range familyNames {
			c.fams[f] = &famStat{Family: f, ByBand: make([]uint64, len(o.bands)+1)}
		}
		c.issu = &issuanceInfo{MaxRatioAbove: 106698}
		c.pooled = &pooledInfo{}
	}
	if o.tasks {
		c.tr = newTaskReplay(o)
	}
	for _, p := range o.files {
		fr := &fileReport{Path: p}
		if fi, err := os.Stat(p); err == nil {
			fr.Bytes = fi.Size()
		} else {
			c.fail("file %s: %v", p, err)
			rep.Verdict = "UNREADABLE"
			return rep, 2
		}
		rep.Files = append(rep.Files, fr)
	}

	jobs := make(chan lineJob, o.workers*8)
	results := make(chan *blockEval, o.workers*8)
	readErr := make(chan error, 1)
	stop := make(chan struct{})
	go func() { readErr <- o.readAll(jobs, stop, rep.Files) }()
	done := make(chan struct{})
	for w := 0; w < o.workers; w++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := range jobs {
				results <- o.evaluate(j)
			}
		}()
	}
	go func() {
		for w := 0; w < o.workers; w++ {
			<-done
		}
		close(results)
	}()
	pending := map[uint64]*blockEval{}
	next := uint64(0)
	stopped := false
	for ev := range results {
		if stopped {
			continue
		}
		pending[ev.seq] = ev
		for {
			e, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			next++
			if !c.add(e) {
				stopped = true
				close(stop)
				break
			}
		}
	}
	if err := <-readErr; err != nil && !stopped {
		c.fail("read: %v", err)
		rep.Verdict = "UNREADABLE"
		return rep, 2
	}
	if stopped {
		rep.Verdict = "UNREADABLE"
		rep.Seconds = time.Since(start).Seconds()
		return rep, 2
	}
	return c.finish(), c.exitCode()
}

// readAll sends every non-empty line of every file, in order.
func (o *checkOptions) readAll(jobs chan<- lineJob, stop <-chan struct{}, files []*fileReport) error {
	defer close(jobs)
	seq := uint64(0)
	for i, fr := range files {
		f, err := os.Open(fr.Path)
		if err != nil {
			return err
		}
		r := bufio.NewReaderSize(f, 4<<20)
		var last byte
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				last = line[len(line)-1]
				body := line
				if last == '\n' {
					body = body[:len(body)-1]
				}
				if len(body) > 0 && body[len(body)-1] == '\r' {
					body = body[:len(body)-1]
				}
				if len(body) > 0 {
					select {
					case jobs <- lineJob{seq: seq, file: i, raw: body}:
						seq++
					case <-stop:
						f.Close()
						return nil
					}
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				f.Close()
				return err
			}
		}
		fr.FinalNewline = last == '\n'
		f.Close()
	}
	return nil
}

func (c *collector) fail(format string, a ...any) {
	c.failed = true
	c.rep.Failures = append(c.rep.Failures, fmt.Sprintf(format, a...))
}

func (c *collector) example(format string, a ...any) {
	if len(c.rep.Journal.Examples) < c.o.maxExamples {
		c.rep.Journal.Examples = append(c.rep.Journal.Examples, fmt.Sprintf(format, a...))
	}
}

// add folds one block in; false stops the run (a line that does not decode).
func (c *collector) add(ev *blockEval) bool {
	j := &c.rep.Journal
	fr := c.rep.Files[ev.file]
	if ev.decodeErr != nil {
		j.DecodeError = fmt.Sprintf("%s: block line %d of the file does not decode: %v", fr.Path, fr.Blocks+1, ev.decodeErr)
		c.fail("%s", j.DecodeError)
		return false
	}
	blk := ev.blk
	if fr.Blocks == 0 {
		fr.First = blk.Height
	}
	fr.Blocks++
	fr.Last = blk.Height
	if j.Blocks == 0 {
		j.FirstHeight, j.FromGenesis = blk.Height, blk.Height == 0
	}
	j.Blocks++
	j.Transactions += uint64(len(blk.Transactions))
	if err := linkErr(c.prev, blk); err != nil {
		j.LinkErrors++
		c.example("link: %v", err)
	}
	if want, ok := c.o.expect[blk.Height]; ok {
		c.expected[blk.Height] = true
		if blk.Hash == want {
			j.Expect = append(j.Expect, fmt.Sprintf("%d ok %s", blk.Height, want))
		} else {
			j.Expect = append(j.Expect, fmt.Sprintf("%d MISMATCH: journal %s, expected %s", blk.Height, blk.Hash, want))
			c.fail("expected hash at %d: journal %s, expected %s", blk.Height, blk.Hash, want)
		}
	}
	if c.o.mode == "check" {
		c.addAuth(ev)
		c.addRules(ev)
		c.addFamilies(ev)
	}
	if c.tr != nil {
		c.tr.add(blk)
	}
	c.prev = &chain.Block{Height: blk.Height, Hash: blk.Hash}
	j.TipHeight, j.TipHash = blk.Height, blk.Hash
	if now := time.Now(); now.Sub(c.lastLog) >= 30*time.Second {
		c.lastLog = now
		fmt.Fprintf(c.o.logw, "%s: at block %d (%d read, %s)\n", c.o.mode, blk.Height, j.Blocks, now.Sub(c.started).Round(time.Second))
	}
	return true
}

func (c *collector) addAuth(ev *blockEval) {
	j, blk := &c.rep.Journal, ev.blk
	if !ev.auth.hashOK {
		j.HashErrors++
		c.example("hash: block %d hash %s is not its contents' hash", blk.Height, blk.Hash)
	} else if ev.auth.authErr != nil {
		j.AuthErrors++
		c.example("schedule/signature: block %d: %v", blk.Height, ev.auth.authErr)
	}
	if blk.ProducerAuth.Signed() {
		j.Signed++
		p := c.prods[blk.ProducerID]
		if p == nil {
			p = &producerCount{ProducerID: blk.ProducerID, First: blk.Height}
			c.prods[blk.ProducerID] = p
		}
		p.Blocks++
		p.Last = blk.Height
	} else {
		j.Unsigned++
		j.LastUnsigned = blk.Height
	}
}

func (c *collector) addRules(ev *blockEval) {
	blk := ev.blk
	if blk.Height == 0 {
		return
	}
	band := bandOf(c.o.bands, blk.Height)
	if s := chain.ScheduledRewardCell(blk.Height); s > 0 {
		r := ev.funderSum / s
		if r > c.issu.MaxRatio {
			c.issu.MaxRatio, c.issu.MaxRatioAt = r, blk.Height
		}
		if blk.Height >= c.issu.MaxRatioAbove && r > c.issu.MaxRatioLate {
			c.issu.MaxRatioLate, c.issu.MaxRatioLateH = r, blk.Height
		}
	}
	if len(ev.broken) == 0 {
		return
	}
	for _, name := range ev.broken {
		rs := c.rules[name]
		if rs == nil {
			rs = &ruleStat{Rule: name, ByBand: make([]uint64, len(c.o.bands)+1)}
			c.rules[name] = rs
		}
		rs.Blocks++
		rs.ByBand[band]++
		rs.LastBlock = blk.Height
		// The rule's transactions in this block (in block order).
		var first, last *example
		for _, tr := range ev.txRules {
			if !contains(tr.rules, name) {
				continue
			}
			rs.Txs++
			reason := ""
			if tr.err != nil {
				reason = tr.err.Error()
			}
			ex := txExample(blk.Height, tr.idx, blk.Transactions[tr.idx], tr.rules, reason)
			if first == nil {
				first = ex
			}
			last = ex
		}
		if first == nil { // a block-level refusal: the issuance rule's sum
			reason := ""
			if ev.firstErr != nil {
				reason = ev.firstErr.Error()
			}
			first = &example{Height: blk.Height, TxIndex: -1, Reason: reason}
			last = first
		}
		if rs.First == nil {
			rs.First = first
		}
		rs.Last = last
	}
	if contains(ev.broken, chain.RC1120RuleIssuance) {
		sched := chain.ScheduledRewardCell(blk.Height)
		if ev.funderSum <= sched*(1+chain.IssuanceSumSlack) {
			c.issu.R1Blocks++
			c.issu.R1Last = blk.Height
		} else {
			c.issu.R2Blocks++
			c.issu.R2Last = blk.Height
			if c.issu.R2First == nil {
				c.issu.R2First = &example{Height: blk.Height, TxIndex: -1, Reason: fmt.Sprintf("funder sum %v over the schedule %v", ev.funderSum, sched)}
			}
		}
	}
}

func (c *collector) addFamilies(ev *blockEval) {
	blk := ev.blk
	band := bandOf(c.o.bands, blk.Height)
	for _, fh := range ev.fams {
		fs := c.fams[fh.fam]
		fs.Txs++
		fs.ByBand[band]++
		if fs.FirstAt == 0 && fs.Txs == 1 {
			fs.FirstAt = blk.Height
		}
		fs.LastAt = blk.Height
		switch fh.verdict {
		case sigOK:
			fs.Verified++
		case sigUnsigned:
			fs.Unsigned++
			fs.LastUns = blk.Height
		case sigFailed:
			fs.Failed++
			ex := txExample(blk.Height, fh.idx, blk.Transactions[fh.idx], nil, fmt.Sprint(fh.err))
			if fs.First == nil {
				fs.First = ex
			}
			fs.Last = ex
			c.fail("signature: block %d tx %d (%s): %v", blk.Height, fh.idx, fh.fam, fh.err)
		}
	}
	for _, i := range ev.pooled {
		c.pooled.Settlements++
		if len(c.pooled.Examples) < 20 {
			c.pooled.Examples = append(c.pooled.Examples, txExample(blk.Height, i, blk.Transactions[i], nil, "pooled Relay settlement source"))
		}
	}
	c.pooled.Mentions += uint64(ev.mentions)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// finish completes the report after the last block.
func (c *collector) finish() *report {
	rep, j := c.rep, &c.rep.Journal
	for _, fr := range rep.Files {
		if fr.Blocks == 0 {
			c.fail("%s holds no block", fr.Path)
		}
		if !fr.FinalNewline && fr.Blocks > 0 {
			c.fail("%s does not end with a newline (a node refuses such a journal)", fr.Path)
		}
	}
	if j.Blocks == 0 {
		c.fail("no blocks were read: an empty journal looks clean")
	}
	if j.LinkErrors+j.HashErrors+j.AuthErrors > 0 {
		c.fail("journal: %d link, %d hash, %d schedule/signature errors", j.LinkErrors, j.HashErrors, j.AuthErrors)
	}
	for h, want := range c.o.expect {
		if !c.expected[h] {
			c.fail("expected hash at %d (%s): the journal has no block %d", h, want, h)
			j.Expect = append(j.Expect, fmt.Sprintf("%d NOT IN THE JOURNAL", h))
		}
	}
	sort.Strings(j.Expect)
	if c.o.mode == "check" {
		// The immutable prefix the producer schedule pins (as a node checks it at
		// boot), when the first file starts at genesis.
		t := c.o.cons.transition
		if j.FromGenesis && t.HistoricalPrefixBytes > 0 {
			if err := t.ValidateJournalPrefix(rep.Files[0].Path); err != nil {
				j.Prefix = "FAILED: " + err.Error()
				c.fail("immutable prefix: %v", err)
			} else {
				j.Prefix = fmt.Sprintf("ok (%d bytes, sha256 %s)", t.HistoricalPrefixBytes, t.HistoricalPrefixSHA256)
			}
		}
		for _, p := range c.prods {
			j.Producers = append(j.Producers, p)
		}
		sort.Slice(j.Producers, func(a, b int) bool { return j.Producers[a].First < j.Producers[b].First })
		rep.CleanFrom = 1
		for _, name := range chain.RC1120RuleNames() {
			rs := c.rules[name]
			rs.CleanFrom = 1
			if rs.Blocks > 0 {
				rs.CleanFrom = rs.LastBlock + 1
			}
			if rs.CleanFrom > rep.CleanFrom {
				rep.CleanFrom = rs.CleanFrom
			}
			rep.Rules = append(rep.Rules, rs)
		}
		if c.o.cleanBy != 0 && rep.CleanFrom > c.o.cleanBy {
			c.fail("rules: clean only from %d, above -clean-by %d", rep.CleanFrom, c.o.cleanBy)
		}
		for _, f := range familyNames {
			rep.Families = append(rep.Families, c.fams[f])
		}
		rep.Issuance, rep.Pooled = c.issu, c.pooled
	}
	if c.tr != nil {
		rep.Tasks = c.tr.finish(c)
	}
	rep.Seconds = time.Since(c.started).Seconds()
	switch {
	case c.failed:
		rep.Verdict = "NOT CLEAN"
	default:
		rep.Verdict = "CLEAN"
	}
	if rep.Failures == nil {
		rep.Failures = []string{}
	}
	return rep
}

func (c *collector) exitCode() int {
	if c.failed {
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// Summary
// ---------------------------------------------------------------------------

func (o *checkOptions) printSummary(w io.Writer, rep *report) {
	p := func(format string, a ...any) { fmt.Fprintf(w, format+"\n", a...) }
	p("qsdm-rc1120-scan %s (%s, %.0f s)", rep.Mode, rep.Started, rep.Seconds)
	for _, l := range rep.Settings {
		p("%s", l)
	}
	p("== journal ==")
	for i, fr := range rep.Files {
		p("file %d  %s  %d bytes  %d blocks  %d..%d  final newline %v", i+1, fr.Path, fr.Bytes, fr.Blocks, fr.First, fr.Last, fr.FinalNewline)
	}
	j := rep.Journal
	p("blocks read               %d (%d..%d, from genesis %v), %d transactions", j.Blocks, j.FirstHeight, j.TipHeight, j.FromGenesis, j.Transactions)
	p("tip                       %d %s", j.TipHeight, j.TipHash)
	if j.DecodeError != "" {
		p("DECODE ERROR              %s", j.DecodeError)
	}
	if rep.Mode == "check" {
		p("link errors               %d", j.LinkErrors)
		p("hash errors               %d", j.HashErrors)
		p("schedule/signature errors %d", j.AuthErrors)
		p("signed blocks             %d", j.Signed)
		for _, pc := range j.Producers {
			p("  producer %s  %d blocks  %d..%d", pc.ProducerID, pc.Blocks, pc.First, pc.Last)
		}
		p("unsigned blocks           %d (last at %d)", j.Unsigned, j.LastUnsigned)
		p("immutable prefix          %s", j.Prefix)
	}
	for _, e := range j.Expect {
		p("expect                    %s", e)
	}
	for _, e := range j.Examples {
		p("  example: %s", e)
	}
	if rep.Mode == "check" && rep.Issuance != nil && rep.Pooled != nil { // nil: the read stopped early
		p("== rc1120 rules, evaluated as if active on every block from height 1 (chain.EvaluateRC1120Rules) ==")
		p("bands: %s", strings.Join(rep.Bands, "  "))
		for _, rs := range rep.Rules {
			p("%-27s blocks %-8d txs %-8d clean_from %-9d by band %v", rs.Rule, rs.Blocks, rs.Txs, rs.CleanFrom, rs.ByBand)
			if rs.Blocks > 0 {
				p("    first: %s", rs.First)
				p("    last:  %s", rs.Last)
			}
		}
		is := rep.Issuance
		p("issuance R1 shape blocks  %d (last %d); R2 amount blocks %d (last %d)", is.R1Blocks, is.R1Last, is.R2Blocks, is.R2Last)
		p("max funder sum/schedule   %.17g at %d; from %d: %.17g at %d", is.MaxRatio, is.MaxRatioAt, is.MaxRatioAbove, is.MaxRatioLate, is.MaxRatioLateH)
		p("rules clean_from (all)    %d", rep.CleanFrom)
		p("== signatures, re-verified with the follower's verifiers ==")
		for _, f := range rep.Families {
			p("%-18s txs %-9d verified %-9d unsigned-allowed %-7d failed %-5d heights %d..%d (by band %v)",
				f.Family, f.Txs, f.Verified, f.Unsigned, f.Failed, f.FirstAt, f.LastAt, f.ByBand)
			if f.Failed > 0 {
				p("    first failure: %s", f.First)
				p("    last failure:  %s", f.Last)
			}
		}
		p("== pooled Relay settlements (source %q) ==", "qsdm-edge-relay-v2")
		p("task actions with that source %d; transactions mentioning it %d", rep.Pooled.Settlements, rep.Pooled.Mentions)
		for _, ex := range rep.Pooled.Examples {
			p("    %s", ex)
		}
	}
	if rep.Tasks != nil {
		rep.Tasks.print(p)
	}
	for _, f := range rep.Failures {
		p("FAILURE: %s", f)
	}
	p("RC1120-SCAN %s %s", strings.ToUpper(rep.Mode), rep.Verdict)
}
