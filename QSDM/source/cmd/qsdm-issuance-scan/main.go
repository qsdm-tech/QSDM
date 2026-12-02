// Command qsdm-issuance-scan shows whether a chain's history passes the
// issuance rule (pkg/chain/issuance_rule.go) before an activation height is
// chosen. It runs the consensus function itself, chain.CheckBlockIssuance,
// with the rule active from -from, on every block of a chain journal, so a
// clean run is a proof for that journal and not an estimate. Read-only: it
// opens the journal, counts and prints.
//
//	qsdm-issuance-scan -chain qsdm_chain.ndjson [-from 1] [-core-config core.toml]
//
// The reward schedule follows the network-rewards setting the core would boot
// with (config.NetworkRewardsFor, the published values when none is set).
// Exit 0 when every block at or above -from passes, 1 otherwise, 2 on bad
// input. clean_from is the lowest height from which every scanned block passes
// to the tip: any activation height at or above it is safe for this journal.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

func main() {
	path := flag.String("chain", "", "chain journal (NDJSON, one block per line)")
	from := flag.Uint64("from", 1, "activation height to test (>= 1)")
	coreCfg := flag.String("core-config", "", "the core's config file, for its network-rewards setting (default: none, the published values)")
	flag.Parse()
	os.Exit(run(*path, *from, *coreCfg, os.Stdout, os.Stderr))
}

// scanBlock is the part of a journal block the rule reads.
type scanBlock struct {
	Height       uint64        `json:"height"`
	Transactions []*mempool.Tx `json:"transactions"`
}

type result struct {
	blocks, checked, violations uint64
	r1, r2                      uint64
	first, last, tip            uint64
	firstErr, lastErr           string
	maxRatio                    float64
	maxRatioAt                  uint64
}

func run(path string, from uint64, coreCfg string, stdout, stderr io.Writer) int {
	if path == "" || from == 0 {
		fmt.Fprintln(stderr, "qsdm-issuance-scan: -chain is required and -from must be >= 1")
		return 2
	}
	var cfg *config.Config
	if coreCfg != "" {
		c, err := config.LoadConfigFile(coreCfg)
		if err != nil {
			fmt.Fprintf(stderr, "qsdm-issuance-scan: %v\n", err)
			return 2
		}
		cfg = c
	}
	nr, published, err := config.NetworkRewardsFor(cfg, os.Getenv)
	if err == nil {
		err = chain.SetNetworkRewards(chain.NetworkRewardsConfig{ActivationHeight: nr.ActivationHeight,
			OpsFund: nr.OpsFund, PlayFund: nr.PlayFund, SecurityFund: nr.SecurityFund})
	}
	if err != nil {
		fmt.Fprintf(stderr, "qsdm-issuance-scan: network rewards: %v\n", err)
		return 2
	}
	chain.SetRC1120RulesHeight(from)
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(stderr, "qsdm-issuance-scan: %v\n", err)
		return 2
	}
	defer f.Close()
	res, err := scan(f)
	if err != nil {
		fmt.Fprintf(stderr, "qsdm-issuance-scan: %v\n", err)
		return 2
	}
	if res.blocks == 0 {
		fmt.Fprintln(stderr, "qsdm-issuance-scan: REFUSING: no blocks were read; an empty journal looks clean")
		return 2
	}
	fmt.Fprintf(stdout, "network rewards           from %d, fingerprint %s (published: %v)\n",
		nr.ActivationHeight, chain.NetworkRewardsFingerprint(), published)
	fmt.Fprintf(stdout, "rule active from          %d\n", from)
	fmt.Fprintf(stdout, "blocks read               %d (tip %d)\n", res.blocks, res.tip)
	fmt.Fprintf(stdout, "blocks checked            %d\n", res.checked)
	fmt.Fprintf(stdout, "max funder sum/schedule   %.17g at %d\n", res.maxRatio, res.maxRatioAt)
	fmt.Fprintf(stdout, "violations                %d (R1 shape %d, R2 amount %d)\n", res.violations, res.r1, res.r2)
	if res.violations == 0 {
		fmt.Fprintf(stdout, "clean_from                %d\n", from)
		fmt.Fprintln(stdout, "ISSUANCE-SCAN CLEAN")
		return 0
	}
	fmt.Fprintf(stdout, "first violation           %d: %s\n", res.first, res.firstErr)
	fmt.Fprintf(stdout, "last violation            %d: %s\n", res.last, res.lastErr)
	fmt.Fprintf(stdout, "clean_from                %d\n", res.last+1)
	fmt.Fprintln(stdout, "ISSUANCE-SCAN NOT CLEAN")
	return 1
}

func scan(r io.Reader) (result, error) {
	var res result
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 256<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var b scanBlock
		if err := json.Unmarshal(line, &b); err != nil {
			return res, fmt.Errorf("block line %d: %w", res.blocks+1, err)
		}
		res.blocks++
		res.tip = b.Height
		if !chain.IssuanceRuleActiveAt(b.Height) {
			continue
		}
		res.checked++
		var sum float64
		for _, tx := range b.Transactions {
			if tx != nil && tx.Sender == chain.MiningRewardFunderAddress {
				sum += tx.Amount
			}
		}
		if sched := chain.ScheduledRewardCell(b.Height); sched > 0 && sum/sched > res.maxRatio {
			res.maxRatio, res.maxRatioAt = sum/sched, b.Height
		}
		err := chain.CheckBlockIssuance(&chain.Block{Height: b.Height, Transactions: b.Transactions})
		if err == nil {
			continue
		}
		if !errors.Is(err, chain.ErrIssuanceRule) {
			return res, err
		}
		res.violations++
		if sum <= chain.ScheduledRewardCell(b.Height)*(1+chain.IssuanceSumSlack) {
			res.r1++
		} else {
			res.r2++
		}
		if res.violations == 1 {
			res.first, res.firstErr = b.Height, err.Error()
		}
		res.last, res.lastErr = b.Height, err.Error()
	}
	return res, sc.Err()
}
