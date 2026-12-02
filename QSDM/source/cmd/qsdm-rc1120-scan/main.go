// Command qsdm-rc1120-scan is the rc1120 history check: it shows whether
// the chain's whole history already passes the rc1120 consensus rules before
// they bind at their activation height, and
// verifies the journal it reads on the way. It grew from qsdm-issuance-scan.
//
//	qsdm-rc1120-scan fetch -config core.toml -out tail.ndjson -from 880377 -prev-hash <hash of 880376>
//	        [-url https://api.qsdm.tech/api/v1] [-per-minute 30]
//	qsdm-rc1120-scan check -config core.toml [-tasks] [-expect HEIGHT:HASH]... [-json report.json]
//	        qsdm_chain.ndjson [tail.ndjson ...]
//	qsdm-rc1120-scan tasks -config core.toml -guard-from HEIGHT [-json report.json] qsdm_chain.ndjson [tail.ndjson ...]
//
// fetch reads blocks from a node's public feed over HTTPS, verifies each one
// (height, prev hash, block hash, producer schedule and signature) before it
// appends it, paces its requests, backs off on 429 and resumes where it
// stopped. check reads one or more NDJSON journals in order as one chain and
// reports, per rc1120 rule and R4 candidate clause (chain.EvaluateRC1120Rules
// forced active on every block from height 1), the refused blocks and
// transactions with the first and last example and clean_from (the lowest
// height from which nothing is refused); the pooled Relay settlements; the
// re-verification of every signed family transaction; and the journal checks:
// contiguous heights, the prev_hash chain, every block hash, the producer
// schedule and every signature, the immutable prefix and any -expect pins.
// With -tasks it rebuilds the task and recovery-capsule state through the boot
// path and reports skips, guard map sizes and guard bases; tasks does that
// with the guard logs beginning at -guard-from.
//
// The consensus settings come from -config, applied as cmd/qsdm main() applies
// them; the producer schedule must be the one the network enforces. Read-only
// apart from fetch's -out and -state and the -json reports.
//
// Exit codes: 0 clean, 1 findings (or fetch's final confirmation failed), 2
// bad input, 3 fetch gave up after repeated failures (run it again to resume).
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "fetch":
		return runFetch(args[1:], stdout, stderr)
	case "check":
		return runCheck(args[1:], "check", stdout, stderr)
	case "tasks":
		return runCheck(args[1:], "tasks", stdout, stderr)
	case "-h", "-help", "--help", "help":
		usage(stdout)
		return 0
	}
	usage(stderr)
	return 2
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage:
  qsdm-rc1120-scan fetch -config core.toml -out tail.ndjson -from H -prev-hash HASH [-url URL] [-per-minute 30]
  qsdm-rc1120-scan check -config core.toml [-tasks] [-expect H:HASH]... [-json out.json] journal.ndjson [more.ndjson ...]
  qsdm-rc1120-scan tasks -config core.toml -guard-from H [-json out.json] journal.ndjson [more.ndjson ...]
Run "qsdm-rc1120-scan <subcommand> -h" for the flags.
`)
}
