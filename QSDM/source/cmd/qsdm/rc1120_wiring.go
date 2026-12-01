package main

// rc1120_wiring.go: the node-process surfaces of the rc1120 rules (the rules
// themselves live in pkg/chain: rc1120_rules.go, issuance_rule.go,
// tx_rules.go, rc1120_shadow.go): where shadow mode starts, and the
// qsdm_rc1120_* metrics.

import (
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/monitoring"
)

// rc1120ShadowStart is the first height shadow mode checks on the live
// producer: the block after the restored tip (the boot tip + 1), so the
// history this node restored is never counted. A node that starts with no
// chain has no boot tip and gets 0 (off) until its next start, so a sync from
// genesis does not count the old history's known exceptions (the early
// rewards the d7 driver sent as plain transfers, below 106,698).
func rc1120ShadowStart(tip *chain.Block) uint64 {
	if tip == nil {
		return 0
	}
	return tip.Height + 1
}

// rc1120ShadowState says in the boot line what shadow mode will do from
// height from.
func rc1120ShadowState(from uint64) string {
	switch {
	case from == 0:
		return "off until the next start: no chain was restored"
	case chain.RC1120RulesActiveAt(from):
		return "nothing to check: the rc1120 rules bind every new block"
	default:
		return "checking new blocks against the rc1120 rules before they bind"
	}
}

// rc1120MetricsCollector exports the rc1120 rules height and the shadow
// counts: what those rules would refuse in the blocks this node committed
// below their height. Every rule is exported, zero included, so rate() over
// them starts at zero.
func rc1120MetricsCollector(p *chain.BlockProducer) monitoring.MetricCollector {
	return func() []monitoring.Metric {
		s := chain.RC1120ShadowStats()
		counter := func(name, help string, v uint64, labels map[string]string) monitoring.Metric {
			return monitoring.Metric{Name: name, Help: help, Type: monitoring.MetricCounter, Value: float64(v), Labels: labels}
		}
		gauge := func(name, help string, v uint64) monitoring.Metric {
			return monitoring.Metric{Name: name, Help: help, Type: monitoring.MetricGauge, Value: float64(v)}
		}
		out := []monitoring.Metric{
			gauge("qsdm_rc1120_rules_activation_height", "First height of the rc1120 consensus rules (0 = not scheduled)", chain.RC1120RulesHeight()),
			gauge("qsdm_rc1120_shadow_from_height", "First height whose blocks shadow mode checks against the rc1120 rules before they bind (0 = off)", p.RC1120ShadowFrom()),
			counter("qsdm_rc1120_shadow_blocks_checked_total", "Committed blocks below the rc1120 rules height checked against those rules as if they were active", s.BlocksChecked, nil),
			counter("qsdm_rc1120_shadow_blocks_refused_total", "Committed blocks below the rc1120 rules height that those rules would refuse", s.BlocksRefused, nil),
		}
		for _, rule := range chain.RC1120RuleNames() {
			out = append(out, counter("qsdm_rc1120_shadow_refusals_total",
				"Committed blocks below the rc1120 rules height that would break this rc1120 rule",
				s.ByRule[rule], map[string]string{"rule": rule}))
		}
		return out
	}
}
