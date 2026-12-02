package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// A journal shaped like the live chain's eras: the genesis seed, a d7-era
// reward sent as a plain transfer, a reward-contract reward, an over-schedule
// reward, then clean blocks.
const journal = `{"height":0,"transactions":[{"ID":"genesis-seed","Sender":"qsdm-system-funder","Recipient":"m","Amount":100}]}
{"height":1,"transactions":[{"ID":"solo-reward-1-m","Sender":"qsdm-system-funder","Recipient":"m","Amount":3.56490987}]}
{"height":2,"transactions":[{"ID":"r2","Sender":"qsdm-system-funder","Recipient":"m","Amount":3.56490987,"contract_id":"qsdm/mining-reward/v1"}]}
{"height":3,"transactions":[{"ID":"r3","Sender":"qsdm-system-funder","Recipient":"m","Amount":90000001,"contract_id":"qsdm/mining-reward/v1"}]}
{"height":4,"transactions":[{"ID":"hb","Sender":"qsdm-system-funder","Recipient":"qsdm-system-funder","Amount":0}]}
{"height":5,"transactions":[{"ID":"a","Sender":"qsdm-system-funder","Recipient":"a","Amount":0.85132176,"contract_id":"qsdm/mining-reward/v1"},{"ID":"b","Sender":"qsdm-system-funder","Recipient":"b","Amount":1.6494359100000002,"contract_id":"qsdm/mining-reward/v1"},{"ID":"c","Sender":"qsdm-system-funder","Recipient":"c","Amount":1.0641522,"contract_id":"qsdm/mining-reward/v1"}]}
`

func scanFile(t *testing.T, body string, from uint64) (int, string) {
	t.Helper()
	t.Cleanup(func() {
		chain.SetRC1120RulesHeight(0)
		_ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{})
	})
	p := filepath.Join(t.TempDir(), "qsdm_chain.ndjson")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run(p, from, "", &out, &errb)
	return code, out.String() + errb.String()
}

func TestScan_FindsBothRulesAndCleanFrom(t *testing.T) {
	code, out := scanFile(t, journal, 1)
	if code != 1 || !strings.Contains(out, "violations                2 (R1 shape 1, R2 amount 1)") ||
		!strings.Contains(out, "clean_from                4") || !strings.Contains(out, "NOT CLEAN") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	if !strings.Contains(out, "max funder sum/schedule   25246080") {
		t.Fatalf("ratio line:\n%s", out)
	}
}

func TestScan_CleanFromTheReportedHeight(t *testing.T) {
	code, out := scanFile(t, journal, 4)
	if code != 0 || !strings.Contains(out, "ISSUANCE-SCAN CLEAN") || !strings.Contains(out, "blocks checked            2") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestScan_RefusesAnEmptyJournal(t *testing.T) {
	if code, out := scanFile(t, "", 1); code != 2 || !strings.Contains(out, "REFUSING") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	if code, _ := scanFile(t, journal, 0); code != 2 {
		t.Fatalf("-from 0 accepted: %d", code)
	}
}
