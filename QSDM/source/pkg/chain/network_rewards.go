package chain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
)

// Network-funded rewards. From one configured activation height H (zero or
// unset: never) four rules apply on every node, in production, validation and
// replay alike:
//
//  1. Block reward 4.56 CELL (NetworkRewardsBlockRewardDust). From H the
//     reward halves when the current epoch's allocation (45,000,000 CELL for
//     epoch 0, then 22,500,000, and so on: EpochAllocationDust) is used up,
//     not every four years. The allocations and the 90,000,000 CELL cap are
//     unchanged. The block that uses up an allocation pays exactly what is
//     left of it. See EmissionSchedule.RewardDustAt and CumulativeDustAt.
//  2. Every mining reward actually paid is split: miner 85 %, Operations 8 %,
//     Play Rewards 5 %, Security 2 % (SplitRewardDust). The fund shares are
//     floored in dust and the miner gets the rest, so the parts sum to the
//     reward exactly. The funds are paid out of the reward, never on top of
//     it: no CELL beyond the schedule.
//  3. The Security share goes to the miner while the Security fund holds at
//     least SecurityFundCeilingDust (100,000 CELL) when the reward is applied.
//     For a pooled (PULSE escrow) reward it goes to the member's own account,
//     not the escrow, so what an escrow receives is decided by the block
//     alone and the boot replay of stored blocks rebuilds it exactly.
//  4. The per-owner epoch cap counts the miner's 85 % share
//     (OwnerCapCountedCell), so the fund shares do not use up a miner's cap.
//
// The three fund addresses belong to the activation. SetNetworkRewards
// refuses an activation height without all three, and every validator must
// use the same four values (NetworkRewardsFingerprint, logged at boot and
// exported as a metric). Blocks below H replay exactly as before.

const (
	// NetworkRewardsBlockRewardDust is the block reward from the activation
	// height: 4.56 CELL.
	NetworkRewardsBlockRewardDust uint64 = 456_000_000

	// The split of every reward paid, in basis points (sum 10,000).
	NetworkRewardsMinerBps    uint64 = 8_500
	NetworkRewardsOpsBps      uint64 = 800
	NetworkRewardsPlayBps     uint64 = 500
	NetworkRewardsSecurityBps uint64 = 200
	networkRewardsBpsTotal    uint64 = 10_000

	// SecurityFundCeilingDust: while the Security fund holds at least this
	// much, its share goes to the miner. 100,000 CELL.
	SecurityFundCeilingDust uint64 = 100_000 * DustPerCell
)

// NetworkRewardsConfig is the activation height and the three fund addresses.
type NetworkRewardsConfig struct {
	ActivationHeight uint64
	OpsFund          string
	PlayFund         string
	SecurityFund     string
}

// ErrNetworkRewardsFunds is returned by SetNetworkRewards for an activation
// height without three valid, distinct fund addresses.
var ErrNetworkRewardsFunds = errors.New("chain: network rewards need three distinct fund addresses")

var networkRewards atomic.Pointer[NetworkRewardsConfig]

// SetNetworkRewards installs the activation. A zero height switches the rules
// off. A non-zero height needs the three fund addresses (64 lowercase hex
// characters each, all different); otherwise it returns an error and leaves
// the previous setting in place.
func SetNetworkRewards(cfg NetworkRewardsConfig) error {
	if cfg.ActivationHeight == 0 {
		networkRewards.Store(nil)
		return nil
	}
	names := make(map[string]string, 3)
	for _, f := range []struct{ name, addr string }{
		{"operations", cfg.OpsFund}, {"play rewards", cfg.PlayFund}, {"security", cfg.SecurityFund},
	} {
		if !isFundAddress(f.addr) {
			return fmt.Errorf("%w: the %s fund %q is not a 64-character lowercase hex address", ErrNetworkRewardsFunds, f.name, f.addr)
		}
		if other, dup := names[f.addr]; dup {
			return fmt.Errorf("%w: the %s and %s funds are the same address", ErrNetworkRewardsFunds, other, f.name)
		}
		names[f.addr] = f.name
	}
	c := cfg
	networkRewards.Store(&c)
	return nil
}

func isFundAddress(a string) bool {
	if len(a) != 64 {
		return false
	}
	for i := 0; i < len(a); i++ {
		c := a[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// NetworkRewards returns the installed activation, if any.
func NetworkRewards() (NetworkRewardsConfig, bool) {
	p := networkRewards.Load()
	if p == nil {
		return NetworkRewardsConfig{}, false
	}
	return *p, true
}

// NetworkRewardsHeight is the activation height (0: never).
func NetworkRewardsHeight() uint64 {
	if p := networkRewards.Load(); p != nil {
		return p.ActivationHeight
	}
	return 0
}

// NetworkRewardsActiveAt reports whether the rules apply to a block at height.
func NetworkRewardsActiveAt(height uint64) bool {
	p := networkRewards.Load()
	return p != nil && height >= p.ActivationHeight
}

// NetworkRewardsFingerprint is a short hash of the four values every
// validator must share ("" when off).
func NetworkRewardsFingerprint() string {
	p := networkRewards.Load()
	if p == nil {
		return ""
	}
	return NetworkRewardsFingerprintOf(*p)
}

// NetworkRewardsFingerprintOf is NetworkRewardsFingerprint of the values in
// c, installed or not (the boot line compares a node's values with the
// published ones by it).
func NetworkRewardsFingerprintOf(c NetworkRewardsConfig) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("qsdm/network-rewards/v1|%d|%s|%s|%s",
		c.ActivationHeight, c.OpsFund, c.PlayFund, c.SecurityFund)))
	return hex.EncodeToString(sum[:8])
}

// RewardSplit is one reward split in dust. Miner+Ops+Play+Security is the
// reward exactly.
type RewardSplit struct {
	Miner, Ops, Play, Security uint64
	// SecurityToMiner is the Security share paid to the miner because the
	// Security fund was at its ceiling (then Security is 0).
	SecurityToMiner uint64
}

// bpsOf is floor(amount*bps/10,000) without overflow for any amount.
func bpsOf(amount, bps uint64) uint64 {
	return amount/networkRewardsBpsTotal*bps + amount%networkRewardsBpsTotal*bps/networkRewardsBpsTotal
}

// SplitRewardDust splits a reward: each fund share is floored, the miner gets
// the rest. With securityFull the Security share goes to the miner.
func SplitRewardDust(amount uint64, securityFull bool) RewardSplit {
	s := RewardSplit{
		Ops:      bpsOf(amount, NetworkRewardsOpsBps),
		Play:     bpsOf(amount, NetworkRewardsPlayBps),
		Security: bpsOf(amount, NetworkRewardsSecurityBps),
	}
	s.Miner = amount - s.Ops - s.Play - s.Security
	if securityFull {
		s.Miner += s.Security
		s.SecurityToMiner = s.Security
		s.Security = 0
	}
	return s
}

// OwnerCapCountedCell is the part of a reward paid at height that counts
// toward its owner's epoch cap: all of it below the activation height, and
// from it the miner's 85 % share (the reward less the three fund shares). A
// Security share paid back to the miner (rule 3) does not count.
func OwnerCapCountedCell(height uint64, amount float64) float64 {
	if !NetworkRewardsActiveAt(height) {
		return amount
	}
	s := SplitRewardDust(rewardDustOf(amount), false)
	if counted := amount - dustToBalance(s.Ops+s.Play+s.Security); counted > 0 {
		return counted
	}
	return 0
}

// rewardDustOf is a reward tx's amount in dust, rounded to the nearest dust
// (4.56 is 456,000,000 dust, not the 455,999,999 a truncation of the float
// product gives). Used only from the activation height.
func rewardDustOf(amount float64) uint64 {
	if !(amount > 0) {
		return 0
	}
	v := math.Round(amount * float64(DustPerCell))
	if v >= float64(math.MaxUint64) {
		return math.MaxUint64
	}
	return uint64(v)
}

// allocationSpan is one epoch of the allocation-based schedule: from start,
// full blocks pay rate, then one block pays rest (if rest > 0). A rate of 0
// means emission has ended.
type allocationSpan struct {
	epoch       uint32
	start       uint64
	full        uint64
	rate        uint64
	rest        uint64
	emittedFrom uint64 // cumulative emission before the span's first block
}

func (sp allocationSpan) blocks() uint64 {
	if sp.rest > 0 {
		return sp.full + 1
	}
	return sp.full
}

func (sp allocationSpan) total() uint64 { return sp.full*sp.rate + sp.rest }

// allocationSpans walks the epochs from activation height h0 (>= 1) with the
// reward base at h0, calling fn for each in order until fn returns false.
// The first epoch is the one whose allocation is not used up by the legacy
// emission of heights 1..h0-1; each later epoch halves the rate.
func (s EmissionSchedule) allocationSpans(h0, base uint64, fn func(allocationSpan) bool) {
	emitted := s.CumulativeEmittedDust(h0 - 1)
	var cum uint64
	start := h0
	first, e0 := true, uint32(0)
	for e := uint32(0); e < 63; e++ {
		cum += s.EpochAllocationDust(e)
		if cum <= emitted {
			continue
		}
		if first {
			first, e0 = false, e
		}
		var rate uint64
		if shift := e - e0; shift < 64 {
			rate = base >> shift
		}
		remaining := cum - emitted
		if rate == 0 {
			fn(allocationSpan{epoch: e, start: start, emittedFrom: emitted})
			return
		}
		sp := allocationSpan{epoch: e, start: start, full: remaining / rate, rate: rate,
			rest: remaining % rate, emittedFrom: emitted}
		if !fn(sp) {
			return
		}
		emitted = cum
		start += sp.blocks()
	}
}

// RewardDustAt is the block reward at height with the network-rewards rule:
// BlockRewardDust below the activation height, the allocation-based 4.56 CELL
// schedule from it. Every node pays and checks rewards with it.
func (s EmissionSchedule) RewardDustAt(height uint64) uint64 {
	h0 := NetworkRewardsHeight()
	if h0 == 0 || height < h0 {
		return s.BlockRewardDust(height)
	}
	return s.allocationRewardAt(h0, NetworkRewardsBlockRewardDust, height)
}

func (s EmissionSchedule) allocationRewardAt(h0, base, height uint64) uint64 {
	var out uint64
	s.allocationSpans(h0, base, func(sp allocationSpan) bool {
		if sp.rate == 0 {
			return false
		}
		switch {
		case height < sp.start+sp.full:
			out = sp.rate
			return false
		case sp.rest > 0 && height == sp.start+sp.full:
			out = sp.rest
			return false
		}
		return true
	})
	return out
}

// CumulativeDustAt is the scheduled emission of heights 1..height under the
// network-rewards rule (CumulativeEmittedDust below the activation height).
func (s EmissionSchedule) CumulativeDustAt(height uint64) uint64 {
	h0 := NetworkRewardsHeight()
	if h0 == 0 || height < h0 {
		return s.CumulativeEmittedDust(height)
	}
	return s.allocationCumulativeAt(h0, NetworkRewardsBlockRewardDust, height)
}

func (s EmissionSchedule) allocationCumulativeAt(h0, base, height uint64) uint64 {
	out := s.CumulativeEmittedDust(h0 - 1)
	s.allocationSpans(h0, base, func(sp allocationSpan) bool {
		if sp.rate == 0 {
			return false
		}
		k := height - sp.start + 1 // blocks of this span through height
		if k >= sp.blocks() {
			out = sp.emittedFrom + sp.total()
			return true
		}
		out = sp.emittedFrom + k*sp.rate
		return false
	})
	return out
}

// RewardCellAt is RewardDustAt as a decimal CELL string (display only).
func (s EmissionSchedule) RewardCellAt(height uint64) string {
	dust := s.RewardDustAt(height)
	return fmt.Sprintf("%d.%0*d", dust/DustPerCell, CellDecimals, dust%DustPerCell)
}

// RemainingDustAt is the cap less CumulativeDustAt.
func (s EmissionSchedule) RemainingDustAt(height uint64) uint64 {
	if e := s.CumulativeDustAt(height); e < s.MiningCapDust {
		return s.MiningCapDust - e
	}
	return 0
}

// EpochAt is the emission epoch of height: the four-year epoch below the
// activation height, the allocation epoch from it.
func (s EmissionSchedule) EpochAt(height uint64) uint32 {
	h0 := NetworkRewardsHeight()
	if h0 == 0 || height < h0 {
		return s.EpochForHeight(height)
	}
	epoch := uint32(MaxHalvings)
	s.allocationSpans(h0, NetworkRewardsBlockRewardDust, func(sp allocationSpan) bool {
		if sp.rate == 0 || height < sp.start+sp.blocks() {
			epoch = sp.epoch
			return false
		}
		return true
	})
	return epoch
}

// NextHalvingAt is the first height of the next epoch (0 when emission has
// ended): NextHalvingHeight below the activation height, but never past the
// activation height itself, where the schedule changes.
func (s EmissionSchedule) NextHalvingAt(height uint64) uint64 {
	h0 := NetworkRewardsHeight()
	if h0 == 0 {
		return s.NextHalvingHeight(height)
	}
	if height < h0 {
		if next := s.NextHalvingHeight(height); next != 0 && next < h0 {
			return next
		}
		return h0
	}
	var next uint64
	s.allocationSpans(h0, NetworkRewardsBlockRewardDust, func(sp allocationSpan) bool {
		if sp.rate == 0 {
			return false
		}
		if end := sp.start + sp.blocks(); height < end {
			next = end
			return false
		}
		return true
	})
	return next
}

// NextHalvingETAAt is the seconds to NextHalvingAt at the target block time.
func (s EmissionSchedule) NextHalvingETAAt(height uint64) uint64 {
	next := s.NextHalvingAt(height)
	if next == 0 || next <= height {
		return 0
	}
	return (next - height) * s.TargetBlockTimeSeconds
}

// rewardSplitFor decides the split of a reward paid at height: active reports
// whether the rules apply; securityBalanceDust is the Security fund's balance
// when the reward is applied.
func rewardSplitFor(height, amountDust, securityBalanceDust uint64) (RewardSplit, NetworkRewardsConfig, bool) {
	p := networkRewards.Load()
	if p == nil || height < p.ActivationHeight {
		return RewardSplit{}, NetworkRewardsConfig{}, false
	}
	return SplitRewardDust(amountDust, securityBalanceDust >= SecurityFundCeilingDust), *p, true
}
