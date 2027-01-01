package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// i8BlocksProbe serves raw blocks {"height":H,"pad":"..."} of about pad(H)
// bytes from start (or from, if higher) to tip.
type i8BlocksProbe struct {
	tip, start uint64
	pad        func(height uint64) int
}

func (p i8BlocksProbe) Tip() uint64 { return p.tip }

func (p i8BlocksProbe) BlocksInRange(from, to uint64) []json.RawMessage {
	if from < p.start {
		from = p.start
	}
	var out []json.RawMessage
	for h := from; h <= to && h <= p.tip; h++ {
		out = append(out, json.RawMessage(fmt.Sprintf(`{"height":%d,"pad":"%s"}`, h, strings.Repeat("x", p.pad(h)))))
	}
	return out
}

func i8ServeChainBlocks(t *testing.T, probe ChainBlocksProbe, query string) ([]byte, ChainBlocksResponse) {
	t.Helper()
	SetChainBlocksProbe(probe)
	t.Cleanup(func() { SetChainBlocksProbe(nil) })
	rec := httptest.NewRecorder()
	(&Handlers{}).ChainBlocksHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/chain/blocks?"+query, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET ?%s: %d %s", query, rec.Code, rec.Body.String())
	}
	body := rec.Body.Bytes()
	var resp ChainBlocksResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	return body, resp
}

func i8Heights(t *testing.T, blocks []json.RawMessage) []uint64 {
	t.Helper()
	out := make([]uint64, len(blocks))
	for i, raw := range blocks {
		h, ok := rawBlockHeight(raw)
		if !ok {
			t.Fatalf("block %d does not decode", i)
		}
		out[i] = h
	}
	return out
}

func TestChainBlocksResponseByteCap(t *testing.T) {
	if ChainBlocksMaxResponseBytes != 8<<20 {
		t.Fatalf("ChainBlocksMaxResponseBytes = %d, want 8 MiB", ChainBlocksMaxResponseBytes)
	}
	if chainBlocksEnvelopeBytes != 95 {
		t.Fatalf("chainBlocksEnvelopeBytes = %d, want 95", chainBlocksEnvelopeBytes)
	}
	const kib = 1024
	heavy := func(uint64) int { return 300 * kib }

	t.Run("cut at a block boundary", func(t *testing.T) {
		probe := i8BlocksProbe{tip: 100, pad: heavy}
		body, resp := i8ServeChainBlocks(t, probe, "from=1&limit=64")
		if len(body) > ChainBlocksMaxResponseBytes {
			t.Fatalf("response %d bytes, cap %d", len(body), ChainBlocksMaxResponseBytes)
		}
		n := len(resp.Blocks)
		if n == 0 || n >= 64 {
			t.Fatalf("%d blocks served, want a cut window", n)
		}
		heights := i8Heights(t, resp.Blocks)
		for i, h := range heights {
			if h != 1+uint64(i) {
				t.Fatalf("heights %v are not contiguous from 1", heights)
			}
		}
		if resp.From != 1 || resp.To != heights[n-1] || resp.Tip != 100 {
			t.Fatalf("tip %d from %d to %d, want 100, 1, %d", resp.Tip, resp.From, resp.To, heights[n-1])
		}
		next := probe.BlocksInRange(heights[n-1]+1, heights[n-1]+1)[0]
		if len(body)+len(next)+1 <= ChainBlocksMaxResponseBytes {
			t.Fatalf("the next block (%d bytes) would still fit in %d", len(next), len(body))
		}
	})

	t.Run("one block over the cap is served alone", func(t *testing.T) {
		probe := i8BlocksProbe{tip: 10, pad: func(h uint64) int {
			if h == 1 {
				return 9 << 20
			}
			return kib
		}}
		_, resp := i8ServeChainBlocks(t, probe, "from=1&limit=64")
		if len(resp.Blocks) != 1 || resp.To != 1 {
			t.Fatalf("%d blocks, to %d; want the 9 MiB block alone, to 1", len(resp.Blocks), resp.To)
		}
	})

	t.Run("small window unchanged", func(t *testing.T) {
		probe := i8BlocksProbe{tip: 200, pad: func(uint64) int { return kib }}
		body, resp := i8ServeChainBlocks(t, probe, "from=10&limit=64")
		if len(resp.Blocks) != 64 || resp.From != 10 || resp.To != 73 {
			t.Fatalf("%d blocks, from %d to %d", len(resp.Blocks), resp.From, resp.To)
		}
		// Byte for byte what the handler always wrote.
		var want bytes.Buffer
		if err := json.NewEncoder(&want).Encode(ChainBlocksResponse{Tip: 200, From: 10, To: 73, Blocks: probe.BlocksInRange(10, 73)}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(body, want.Bytes()) {
			t.Fatal("an uncut response changed")
		}
	})

	t.Run("probe starting above from", func(t *testing.T) {
		probe := i8BlocksProbe{tip: 100, start: 25, pad: heavy}
		_, resp := i8ServeChainBlocks(t, probe, "from=20&limit=64")
		n := len(resp.Blocks)
		if n == 0 || n >= 64 {
			t.Fatalf("%d blocks served, want a cut window", n)
		}
		heights := i8Heights(t, resp.Blocks)
		if heights[0] != 25 || resp.To != heights[n-1] || resp.To == 20+uint64(n)-1 {
			t.Fatalf("heights %v, to %d: to must be the last served height", heights, resp.To)
		}
	})
}

func TestCapChainBlocks(t *testing.T) {
	block := func(n int) json.RawMessage { return json.RawMessage(strings.Repeat("x", n)) }
	if capChainBlocks(nil) != 0 {
		t.Fatal("no blocks")
	}
	if got := capChainBlocks([]json.RawMessage{block(ChainBlocksMaxResponseBytes * 2)}); got != 1 {
		t.Fatalf("a lone oversize block: %d, want 1", got)
	}
	// Two blocks and their two counted commas fill the cap exactly.
	room := ChainBlocksMaxResponseBytes - chainBlocksEnvelopeBytes - 2
	a, b := room/2, room-room/2
	if got := capChainBlocks([]json.RawMessage{block(a), block(b), block(1)}); got != 2 {
		t.Fatalf("two blocks filling the cap exactly: %d, want 2", got)
	}
	if got := capChainBlocks([]json.RawMessage{block(a), block(b + 1)}); got != 1 {
		t.Fatalf("one byte over the cap: %d, want 1", got)
	}
}
