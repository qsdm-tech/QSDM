package main

// hl2_enrollment.go: reopened enrollment on the producer.
//
// With QSDM_HL2_ENROLLMENT_OPEN=1 (pkg/api parses it with the recovery
// policy; it needs QSDM_RECOVERY_SIGNED_TRANSFERS_ENABLED=1) main():
//   - routes POST /api/v1/mining/enroll and /unenroll through
//     hl2EnrollmentSubmitter: a global token bucket
//     (QSDM_HL2_ENROLLMENT_MAX_PER_MIN, default 30; since rc1112 a second
//     bucket of the same rate for enrollments that lock the bond up front), then
//     chain.BlockProducer.EnrollmentSubmitter (reserved IDs, receipts-ID
//     uniqueness, the read-only apply dry run against the committed tip), then
//     the pool (signature and stateless fields);
//   - runs the I7 audit (H8 a, and the Ledger's) with
//     legacymining.TxFamilyPolicy{Enrollment: true}, so a qsdm/enroll/v2 tx
//     in a local block is clean (v1 enrollment and every other family still
//     violate);
//   - indexes new owners' operator keys at H8 (hl2IndexOperatorKeys), after
//     the block is durable (H7), with the same code as boot step S14b;
//   - registers the hl2_enrollment_* metrics.
//
// With the switch off none of this is installed, and the binary behaves as
// before (TestHL2EnrollmentSwitchOffWiring pins it).

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/pkg/api"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/monitoring"
)

// hl2EnrollmentRateEnv sets the global enroll/unenroll admission rate.
const hl2EnrollmentRateEnv = "QSDM_HL2_ENROLLMENT_MAX_PER_MIN"

const (
	hl2EnrollmentRateDefault = 30
	hl2EnrollmentRateMax     = 600
)

// hl2EnrollmentRate parses QSDM_HL2_ENROLLMENT_MAX_PER_MIN: unset is the
// default; otherwise an integer in 1..600.
func hl2EnrollmentRate(getenv func(string) string) (int, error) {
	v := strings.TrimSpace(getenv(hl2EnrollmentRateEnv))
	if v == "" {
		return hl2EnrollmentRateDefault, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > hl2EnrollmentRateMax {
		return 0, fmt.Errorf("%s must be an integer in 1..%d, got %q", hl2EnrollmentRateEnv, hl2EnrollmentRateMax, v)
	}
	return n, nil
}

// hl2TokenBucket is a global per-minute bucket (capacity = rate).
type hl2TokenBucket struct {
	mu     sync.Mutex
	rate   float64 // tokens per minute
	tokens float64
	last   time.Time
	now    func() time.Time
}

func newHL2TokenBucket(perMin int, now func() time.Time) *hl2TokenBucket {
	if now == nil {
		now = time.Now
	}
	return &hl2TokenBucket{rate: float64(perMin), tokens: float64(perMin), last: now(), now: now}
}

func (b *hl2TokenBucket) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.now()
	if el := t.Sub(b.last); el > 0 {
		b.tokens = math.Min(b.rate, b.tokens+el.Minutes()*b.rate)
	}
	b.last = t
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (b *hl2TokenBucket) refund() {
	b.mu.Lock()
	b.tokens = math.Min(b.rate, b.tokens+1)
	b.mu.Unlock()
}

// hl2EnrollmentStats are the hl2_enrollment_* counters.
type hl2EnrollmentStats struct {
	// admission[kind][result]: kind 0 enroll, 1 unenroll, 2 other;
	// result 0 admitted, 1 rate-limited, 2 rejected.
	admission     [3][3]atomic.Uint64
	sealed        [2]atomic.Uint64 // enrollment txs in local durable blocks: enroll, unenroll
	keysAdded     atomic.Uint64    // operator keys indexed at H8
	keysStoreErrs atomic.Uint64    // operator_keys writes that failed at H8
}

var hl2EnrollStats hl2EnrollmentStats

var hl2AdmissionKinds = [3]string{"enroll", "unenroll", "other"}
var hl2AdmissionResults = [3]string{"admitted", "rate-limited", "rejected"}

func hl2EnrollmentKind(tx *mempool.Tx) int {
	if tx == nil {
		return 2
	}
	switch k, err := enrollment.PeekKind(tx.Payload); {
	case err != nil:
		return 2
	case k == enrollment.PayloadKindEnroll:
		return 0
	case k == enrollment.PayloadKindUnenroll:
		return 1
	}
	return 2
}

// hl2EnrollmentSubmitter is the api.MempoolSubmitter of the enroll routes.
type hl2EnrollmentSubmitter struct {
	inner api.MempoolSubmitter // chain.BlockProducer.EnrollmentSubmitter()
	limit *hl2TokenBucket      // the shared lane: deferred-bond enrollments, unenrolls, anything else
	// bonded is the sign-up lane of enrollments that lock the full bond up front
	// (rc1112): see lane.
	bonded *hl2TokenBucket
	stats  *hl2EnrollmentStats
	log    func(msg string, kv ...any)
}

var errHL2EnrollmentRate = errors.New("enrollment admission rate limit; retry later")

// lane picks the token bucket for tx (rc1112; the owner's choice of 2026-11-14,
// "separate lane"). An enrollment that locks the full bond up front has a lane
// of its own, so free deferred-bond enrollments, which cost only the enrollment
// postage, can never use up the admissions of miners who pay the bond. Only an
// admitted transaction keeps its token (a refused one is refunded), so the
// bonded lane fills only with enrollments that each lock the bond. Unenrolls
// stay in the shared lane: an unenroll of a cheap deferred enrollment must not
// compete with bonded sign-ups. Both lanes run at
// QSDM_HL2_ENROLLMENT_MAX_PER_MIN; there is no new number.
func (s *hl2EnrollmentSubmitter) lane(tx *mempool.Tx, kind int) *hl2TokenBucket {
	if s.bonded == nil || tx == nil || kind != 0 {
		return s.limit
	}
	if p, err := enrollment.DecodeEnrollPayload(tx.Payload); err == nil && p.BondMode != enrollment.BondModeMiningRewards {
		return s.bonded
	}
	return s.limit
}

func (s *hl2EnrollmentSubmitter) Add(tx *mempool.Tx) error {
	kind := hl2EnrollmentKind(tx)
	id, sender := "", ""
	if tx != nil {
		id, sender = tx.ID, tx.Sender
	}
	bucket := s.lane(tx, kind)
	if !bucket.take() {
		s.stats.admission[kind][1].Add(1)
		// ErrMempoolFull maps to 503 in the handler: a back-off signal.
		return fmt.Errorf("%w: %v", mempool.ErrMempoolFull, errHL2EnrollmentRate)
	}
	if err := s.inner.Add(tx); err != nil {
		bucket.refund()
		s.stats.admission[kind][2].Add(1)
		s.log("hl2: enrollment tx rejected", "kind", hl2AdmissionKinds[kind], "tx_id", id, "sender", sender, "error_str", err.Error())
		return err
	}
	s.stats.admission[kind][0].Add(1)
	s.log("hl2: enrollment tx admitted", "kind", hl2AdmissionKinds[kind], "tx_id", id, "sender", sender)
	return nil
}

// hl2EnrollmentRuntime is the H8 part of reopened enrollment: it counts the enrollment txs
// of each local durable block and indexes new owners' operator keys.
type hl2EnrollmentRuntime struct {
	parts     *hl1CanaryParts
	storeOpen atomic.Bool // set after S7-S14 (the Store is open)
	stats     *hl2EnrollmentStats
}

// afterH8 runs at H8 for a local durable block (after the I7 audit).
func (r *hl2EnrollmentRuntime) afterH8(blk *chain.Block) {
	if r == nil || blk == nil {
		return
	}
	n := 0
	for _, tx := range blk.Transactions {
		if tx == nil || tx.ContractID != enrollment.SignedContractID {
			continue
		}
		n++
		if k := hl2EnrollmentKind(tx); k < 2 {
			r.stats.sealed[k].Add(1)
		}
	}
	if n > 0 {
		hl2IndexOperatorKeys(r.parts, blk, r.storeOpen.Load(), r.stats)
	}
}

// hl2IndexOperatorKeys is the runtime twin of hl2HydrateOperatorKeys (S14b)
// for one durable block: every key in blk of an enrollment owner is added to
// the index (legacymining.AddOperatorKeys, the code S14b uses) and, with an
// open Store, written to operator_keys. A store error is logged and counted;
// the in-memory key stays (the chain is the source; the next S14b writes it).
// With a version 1 config, or without the canary machinery, it does nothing.
func hl2IndexOperatorKeys(c *hl1CanaryParts, blk *chain.Block, storeOpen bool, stats *hl2EnrollmentStats) legacymining.OperatorKeyReport {
	if !c.enabled() || c.keys == nil || c.view == nil || blk == nil {
		return legacymining.OperatorKeyReport{}
	}
	owners := c.view.Owners()
	found := legacymining.OperatorKeysFromBlocks([]*chain.Block{blk}, func(o string) bool { return owners[o] })
	if len(found) == 0 {
		return legacymining.OperatorKeyReport{}
	}
	var store legacymining.OperatorKeyStore
	if storeOpen {
		store = c.store
	}
	rep, err := legacymining.AddOperatorKeys(c.keys, store, found)
	if stats != nil {
		stats.keysAdded.Add(uint64(rep.New))
	}
	log := hl1Logger()
	if err != nil {
		if stats != nil {
			stats.keysStoreErrs.Add(1)
		}
		log.Error("hl2: operator keys: operator_keys write failed at H8; the keys are indexed in memory",
			"height", blk.Height, "error_str", err.Error())
	}
	if rep.New > 0 {
		log.Info("hl2: operator keys indexed from a sealed block",
			"height", blk.Height, "new", rep.New, "persisted", rep.Persisted, "total", rep.Total)
	}
	return rep
}

// hl2EnrollmentMetricsCollector exports the reopened-enrollment metrics. It is registered
// only with the switch on.
func hl2EnrollmentMetricsCollector(s *hl2EnrollmentStats, perMin int) monitoring.MetricCollector {
	return func() []monitoring.Metric {
		var out []monitoring.Metric
		out = append(out, monitoring.Metric{Name: "hl2_enrollment_open", Help: "1 when the producer admits enroll/unenroll txs (QSDM_HL2_ENROLLMENT_OPEN)", Type: monitoring.MetricGauge, Value: 1})
		out = append(out, monitoring.Metric{Name: "hl2_enrollment_admission_max_per_min", Help: "Global enroll/unenroll admission rate (QSDM_HL2_ENROLLMENT_MAX_PER_MIN)", Type: monitoring.MetricGauge, Value: float64(perMin)})
		for k, kind := range hl2AdmissionKinds {
			for r, result := range hl2AdmissionResults {
				out = append(out, monitoring.Metric{Name: "hl2_enrollment_admission_total",
					Help: "Signature-valid enroll/unenroll txs at the producer's admission, by kind and result",
					Type: monitoring.MetricCounter, Value: float64(s.admission[k][r].Load()),
					Labels: map[string]string{"kind": kind, "result": result}})
			}
		}
		for k, kind := range hl2AdmissionKinds[:2] {
			out = append(out, monitoring.Metric{Name: "hl2_enrollment_sealed_total",
				Help: "qsdm/enroll/v2 txs in local durable blocks, by kind", Type: monitoring.MetricCounter,
				Value: float64(s.sealed[k].Load()), Labels: map[string]string{"kind": kind}})
		}
		for code, routes := range api.HL2EnrollmentHTTPStats() {
			for route, n := range routes {
				out = append(out, monitoring.Metric{Name: "hl2_enrollment_http_responses_total",
					Help: "Responses of the enroll/unenroll routes, by route and status code (signature and shape failures included)",
					Type: monitoring.MetricCounter, Value: float64(n),
					Labels: map[string]string{"route": route, "code": code}})
			}
		}
		out = append(out,
			monitoring.Metric{Name: "hl2_enrollment_operator_keys_added_total", Help: "Operator keys indexed at H8 from sealed enrollment blocks", Type: monitoring.MetricCounter, Value: float64(s.keysAdded.Load())},
			monitoring.Metric{Name: "hl2_enrollment_operator_keys_store_errors_total", Help: "operator_keys writes that failed at H8 (keys stay indexed in memory)", Type: monitoring.MetricCounter, Value: float64(s.keysStoreErrs.Load())},
		)
		return out
	}
}

// hl2InstallEnrollmentSubmitter installs the enroll/unenroll submitter of
// the producer (main, after S14b and before the API serves). Without local
// block production nothing could seal the txs, so the routes get 503
// (api.SetEnrollmentMempool(nil)) instead of the raw pool.
func hl2InstallEnrollmentSubmitter(bp *chain.BlockProducer, perMin int, localBlockProduction bool) {
	log := hl1Logger()
	if !localBlockProduction || bp == nil {
		api.SetEnrollmentMempool(nil)
		log.Error("hl2: enrollment open but this node does not produce blocks; enroll/unenroll answer 503",
			"env_var", api.HL2EnrollmentOpenEnv)
		return
	}
	api.SetEnrollmentMempool(newHL2EnrollmentSubmitter(bp.EnrollmentSubmitter(), perMin, nil))
	log.Info("hl2: enrollment open: POST /api/v1/mining/enroll and /unenroll admit signed qsdm/enroll/v2 txs",
		"env_var", api.HL2EnrollmentOpenEnv, "max_per_min", perMin)
}

func newHL2EnrollmentSubmitter(inner api.MempoolSubmitter, perMin int, now func() time.Time) *hl2EnrollmentSubmitter {
	return &hl2EnrollmentSubmitter{
		inner:  inner,
		limit:  newHL2TokenBucket(perMin, now),
		bonded: newHL2TokenBucket(perMin, now),
		stats:  &hl2EnrollStats,
		log: func(msg string, kv ...any) {
			hl1Logger().Info(msg, kv...)
		},
	}
}
