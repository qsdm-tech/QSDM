package hl1tail

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// sizedChain is testChain(n) with block big's ProducerID padded so that its
// journal line, '\n' included, is exactly lineBytes long. A block hash has a
// fixed length, so only the padding changes the line's length.
func sizedChain(t *testing.T, n, big, lineBytes int) []*chain.Block {
	t.Helper()
	blocks := testChain(n)
	prev := ""
	for i, b := range blocks {
		b.PrevHash = prev
		if i == big {
			b.ProducerID = "p"
			b.Hash = chain.ComputeBlockHash(b)
			pad := lineBytes - len(blockLine(t, b)) + 1
			if pad < 1 {
				t.Fatalf("setup: a block line is longer than %d bytes", lineBytes)
			}
			b.ProducerID = strings.Repeat("p", pad)
		}
		b.Hash = chain.ComputeBlockHash(b)
		prev = b.Hash
	}
	return blocks
}

// sizedReceiptLine is the receipt line of tx id at height h, padded through
// its error text to exactly lineBytes, '\n' included.
func sizedReceiptLine(t *testing.T, id string, h uint64, lineBytes int) []byte {
	t.Helper()
	r := &chain.TxReceipt{TxID: id, BlockHeight: h, Status: chain.ReceiptFailed, Error: "e", Timestamp: time.Unix(int64(h), 0).UTC()}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Error = strings.Repeat("e", lineBytes-len(data))
	if data, err = json.Marshal(r); err != nil {
		t.Fatal(err)
	}
	if len(data)+1 != lineBytes {
		t.Fatalf("setup: the receipt line is %d bytes, want %d", len(data)+1, lineBytes)
	}
	return append(data, '\n')
}

// Each file is read with the line limit of its core loader. A journal line
// over 4 MiB, which chain.LoadChainNDJSON takes (its limit is
// chain.MaxJournalLineBytes), passes every journal scan here too, and an
// unterminated one is decoded and gated on W. The receipts file keeps the
// 4 MiB of chain.ReceiptStore.LoadNDJSON.
func TestLineLimitsAreTheCoreLoaders(t *testing.T) {
	const big = 5 << 20 // over the receipts limit, far under the journal limit
	if big <= maxReceiptLineBytes || big >= chain.MaxJournalLineBytes {
		t.Fatal("setup: the big line is not between the two limits")
	}
	blocks := sizedChain(t, 5, 2, big)
	if got := len(blockLine(t, blocks[2])); got != big {
		t.Fatalf("setup: block 2's line is %d bytes, want %d", got, big)
	}

	t.Run("journal line over 4 MiB", func(t *testing.T) {
		dir := t.TempDir()
		const torn = `{"height":5`
		full := writeJournal(t, dir, blocks, torn)
		writeW(t, dir, wmark(4, blocks[4].Hash))
		journal := filepath.Join(dir, JournalFile)
		r := runTool(t, dir, nil, "trim-fragment", "--file", "journal")
		if r.code != 0 || lastResult(t, r)["result"] != "trimmed" {
			t.Fatalf("trim-fragment --file journal: %s", r)
		}
		if got := readFile(t, journal); !bytes.Equal(got, full[:len(full)-len(torn)]) {
			t.Fatalf("journal after trim is %d bytes, want the %d complete bytes", len(got), len(full)-len(torn))
		}
		loaded, err := chain.LoadChainNDJSON(journal)
		if err != nil || len(loaded) != 5 || loaded[2].Hash != blocks[2].Hash {
			t.Fatalf("chain.LoadChainNDJSON: %d blocks, %v", len(loaded), err)
		}
		// A subcommand that needs the whole journal (completeJournalTip).
		if r := runTool(t, dir, nil, "trim-fragment", "--file", "receipts"); r.code != 0 || lastResult(t, r)["result"] != "absent" {
			t.Fatalf("trim-fragment --file receipts: %s", r)
		}
	})

	t.Run("unterminated block over 4 MiB at or below W", func(t *testing.T) {
		dir := t.TempDir()
		small := testChain(5)
		writeJournal(t, dir, small, strings.TrimSuffix(string(blockLine(t, blocks[2])), "\n"))
		writeW(t, dir, wmark(4, small[4].Hash))
		// The core loader would load it as a block at height 2.
		if loaded, err := chain.LoadChainNDJSON(filepath.Join(dir, JournalFile)); err != nil || len(loaded) != 6 || loaded[5].Height != 2 {
			t.Fatalf("chain.LoadChainNDJSON: %d blocks, %v", len(loaded), err)
		}
		before := treeHash(t, dir)
		r := runTool(t, dir, nil, "trim-fragment", "--file", "journal")
		if r.code != 2 || !strings.Contains(r.stderr, "complete block at height 2 <= W=4") {
			t.Fatalf("want exit 2 for a complete block at or below W: %s", r)
		}
		if treeHash(t, dir) != before {
			t.Fatal("a refused trim changed the state directory")
		}
	})

	for _, tc := range []struct {
		name      string
		lineBytes int
		refused   bool
	}{
		{name: "receipt line of 4 MiB", lineBytes: maxReceiptLineBytes},
		{name: "receipt line one byte over 4 MiB", lineBytes: maxReceiptLineBytes + 1, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeJournal(t, dir, testChain(5), "")
			path := filepath.Join(dir, ReceiptsFile)
			writeFile(t, path, sizedReceiptLine(t, "a", 3, tc.lineBytes))
			before := treeHash(t, dir)
			r := runTool(t, dir, nil, "trim-fragment", "--file", "receipts")
			_, preErr := PreTrimReceipts(path, 5, testNow)
			n, loadErr := chain.NewReceiptStore().LoadNDJSON(path)
			if !tc.refused {
				if r.code != 0 || lastResult(t, r)["result"] != "no-fragment" || preErr != nil || loadErr != nil || n != 1 {
					t.Fatalf("trim-fragment: %s\npre-trim: %v\nReceiptStore.LoadNDJSON: %d, %v", r, preErr, n, loadErr)
				}
				return
			}
			want := fmt.Sprintf("%s line 1 (byte 0) exceeds the %d-byte loader limit", ReceiptsFile, maxReceiptLineBytes)
			if r.code != 2 || !strings.Contains(r.stderr, want) || preErr == nil || !strings.Contains(preErr.Error(), want) {
				t.Fatalf("want %q from trim-fragment and the pre-trim: %s\npre-trim: %v", want, r, preErr)
			}
			if !errors.Is(loadErr, bufio.ErrTooLong) {
				t.Fatalf("ReceiptStore.LoadNDJSON: %v, want bufio.ErrTooLong", loadErr)
			}
			if treeHash(t, dir) != before {
				t.Fatal("a refusal changed the state directory")
			}
		})
	}
}

// The journal limit is exactly chain.MaxJournalLineBytes, as in the core: a
// line of that many bytes ('\n' included) is read, and one byte more is
// refused here and by chain.LoadChainNDJSON.
func TestJournalLineLimitIsMaxJournalLineBytes(t *testing.T) {
	if testing.Short() {
		t.Skip("writes journal lines of 64 MiB")
	}
	t.Run("a line of exactly the limit", func(t *testing.T) {
		dir := t.TempDir()
		data := writeJournal(t, dir, sizedChain(t, 3, 1, chain.MaxJournalLineBytes), "")
		if lines := bytes.SplitAfter(data, []byte("\n")); len(lines) < 2 || len(lines[1]) != chain.MaxJournalLineBytes {
			t.Fatal("setup: the second journal line is not exactly the limit")
		}
		if r := runTool(t, dir, nil, "trim-fragment", "--file", "receipts"); r.code != 0 || lastResult(t, r)["result"] != "absent" {
			t.Fatalf("trim-fragment --file receipts: %s", r)
		}
		if loaded, err := chain.LoadChainNDJSON(filepath.Join(dir, JournalFile)); err != nil || len(loaded) != 3 {
			t.Fatalf("chain.LoadChainNDJSON: %d blocks, %v", len(loaded), err)
		}
	})
	t.Run("one byte over the limit", func(t *testing.T) {
		dir := t.TempDir()
		first := blockLine(t, testChain(1)[0])
		writeFile(t, filepath.Join(dir, JournalFile), cat(first, bytes.Repeat([]byte("x"), chain.MaxJournalLineBytes), []byte("\n")))
		r := runTool(t, dir, nil, "trim-fragment", "--file", "receipts")
		want := fmt.Sprintf("%s line 2 (byte %d) exceeds the %d-byte loader limit", JournalFile, len(first), chain.MaxJournalLineBytes)
		if r.code != 2 || !strings.Contains(r.stderr, want) {
			t.Fatalf("want %q: %s", want, r)
		}
		if _, err := chain.LoadChainNDJSON(filepath.Join(dir, JournalFile)); !errors.Is(err, bufio.ErrTooLong) {
			t.Fatalf("chain.LoadChainNDJSON: %v, want bufio.ErrTooLong", err)
		}
	})
}
