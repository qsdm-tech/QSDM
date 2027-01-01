package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// spanProbe records the ranges the handler asks for.
type spanProbe struct {
	tip   uint64
	spans [][2]uint64
}

func (p *spanProbe) Tip() uint64 { return p.tip }
func (p *spanProbe) HeadersInRange(from, to uint64) []MiningBlockHeader {
	p.spans = append(p.spans, [2]uint64{from, to})
	return nil
}

// No query may make the handler ask for more than MiningBlocksMaxLimit headers:
// to-from+1 wraps to 0 over the full uint64 range.
func TestMiningBlocks_RangeCapCannotWrap(t *testing.T) {
	t.Cleanup(func() { SetMiningBlocksProbe(nil) })
	const tip = 1_450_000
	const max = "18446744073709551615"
	for _, c := range []struct {
		query    string
		code     int
		from, to uint64 // the range asked for with 200
	}{
		{"from=0&to=" + max, http.StatusBadRequest, 0, 0},
		{"from=1&to=" + max, http.StatusBadRequest, 0, 0},
		{"from=0&to=18446744073709551614", http.StatusBadRequest, 0, 0},
		{"from=0&to=200", http.StatusBadRequest, 0, 0},
		{"from=0&to=199", http.StatusOK, 0, 199},
		{"to=" + max, http.StatusOK, tip - 19, tip},
		{"to=" + max + "&limit=" + max, http.StatusOK, tip - 199, tip},
		{"to=1450005", http.StatusOK, tip - 19, tip},
		{"from=1449990&to=" + max, http.StatusOK, 1449990, tip},
		{"from=1449990", http.StatusOK, 1449990, tip},
		{"from=1450001&to=1450010", http.StatusOK, 1450001, 1450010}, // above the tip: the probe has nothing
		{"from=1450001&to=" + max, http.StatusBadRequest, 0, 0},
		{"from=" + max + "&to=" + max, http.StatusOK, 18446744073709551615, 18446744073709551615},
		{"to=5", http.StatusOK, 0, 5},
	} {
		p := &spanProbe{tip: tip}
		SetMiningBlocksProbe(p)
		rec := httptest.NewRecorder()
		(&Handlers{}).MiningBlocksHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/mining/blocks?"+c.query, nil))
		if rec.Code != c.code {
			t.Errorf("%s: code %d, want %d (%s)", c.query, rec.Code, c.code, rec.Body.String())
			continue
		}
		if c.code != http.StatusOK {
			if len(p.spans) != 0 {
				t.Errorf("%s: refused, but asked for %v", c.query, p.spans)
			}
			continue
		}
		if len(p.spans) != 1 || p.spans[0] != [2]uint64{c.from, c.to} {
			t.Errorf("%s: asked for %v, want [%d %d]", c.query, p.spans, c.from, c.to)
		}
		var resp MiningBlocksResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.From != c.from || resp.To != c.to || resp.Tip != tip {
			t.Errorf("%s: response %+v, err %v", c.query, resp, err)
		}
	}
}
