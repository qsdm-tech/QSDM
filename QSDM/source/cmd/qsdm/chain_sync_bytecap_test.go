package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/api"
)

// i8PaddedBlocksProbe serves blocks 0..tip of about pad bytes each.
type i8PaddedBlocksProbe struct {
	tip uint64
	pad int
}

func (p i8PaddedBlocksProbe) Tip() uint64 { return p.tip }

func (p i8PaddedBlocksProbe) BlocksInRange(from, to uint64) []json.RawMessage {
	var out []json.RawMessage
	for h := from; h <= to && h <= p.tip; h++ {
		out = append(out, json.RawMessage(fmt.Sprintf(`{"height":%d,"pad":"%s"}`, h, strings.Repeat("p", p.pad))))
	}
	return out
}

// The unchanged follower loop (syncHTTPChainSource, identical in 945d8c0 and
// 89e8892) crosses windows that the i8 /chain/blocks handler cuts at
// api.ChainBlocksMaxResponseBytes: it appends each short window and asks
// again from its new tip. On 89e8892 the first window of 64 blocks of about
// 600 KB (about 38 MB) never decodes under the follower's 32 MiB limit, and
// the follower retries it forever.
func TestSyncHTTPChainSourceCrossesByteCappedWindows(t *testing.T) {
	const tip = 64
	probe := i8PaddedBlocksProbe{tip: tip, pad: 600_000}
	if size := tip * (probe.pad + 40); size <= 32<<20 {
		t.Fatalf("setup: a full window is %d bytes, under the follower's 32 MiB limit", size)
	}
	api.SetChainBlocksProbe(probe)
	t.Cleanup(func() { api.SetChainBlocksProbe(nil) })
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/chain/blocks", (&api.Handlers{}).ChainBlocksHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	producer := &fakeHTTPChainSyncProducer{hasTip: true, tip: 0}
	calls := 0
	for ; producer.tip < tip; calls++ {
		if calls == 20 {
			t.Fatalf("follower at %d of %d after %d calls", producer.tip, tip, calls)
		}
		before := producer.tip
		_, remote, err := syncHTTPChainSource(context.Background(), server.Client(), producer, server.URL+"/api/v1",
			httpChainSyncMaxWindowsPerRun, nil)
		if remote != tip {
			t.Fatalf("call %d: remote tip %d, err %v", calls+1, remote, err)
		}
		if producer.tip == before {
			t.Fatalf("call %d: no progress from %d: %v", calls+1, before, err)
		}
	}
	if len(producer.heights) != tip || producer.heights[0] != 1 || producer.heights[tip-1] != tip {
		t.Fatalf("appended %d blocks, want heights 1..%d", len(producer.heights), tip)
	}
	if calls < 2 {
		t.Fatalf("caught up in %d call(s): the windows were not cut", calls)
	}
	t.Logf("caught up 64 blocks of about %d KB in %d calls", probe.pad/1000, calls)
}
