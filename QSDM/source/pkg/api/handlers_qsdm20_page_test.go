package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// qsdm20PageProvider serves n tokens, n holders of every token and n balances
// for every address, in the orders the state store uses.
type qsdm20PageProvider struct{ n int }

func pageHex(prefix byte, i int) string {
	s := fmt.Sprintf("%c%063x", prefix, i)
	return s
}

func (p qsdm20PageProvider) Tokens() []chain.QSDM20Token {
	out := make([]chain.QSDM20Token, p.n)
	for i := range out {
		out[i] = chain.QSDM20Token{ID: pageHex('a', i), CreatedHeight: 5}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (p qsdm20PageProvider) Token(id string) (chain.QSDM20Token, bool) {
	return chain.QSDM20Token{ID: id}, true
}
func (p qsdm20PageProvider) Holders(string) ([]chain.QSDM20Holder, bool) {
	out := make([]chain.QSDM20Holder, p.n)
	for i := range out {
		out[i] = chain.QSDM20Holder{Address: pageHex('b', i), Balance: "7"}
	}
	return out, true
}
func (p qsdm20PageProvider) BalancesOf(string) []chain.QSDM20Balance {
	out := make([]chain.QSDM20Balance, p.n)
	for i := range out {
		out[i] = chain.QSDM20Balance{Token: pageHex('c', i), Balance: "1"}
	}
	return out
}
func (p qsdm20PageProvider) LastStateRoot() string { return "root" }

// Every QSDM-20 list route returns QSDM20ListDefaultLimit (200) items when
// no limit is given, honours an explicit limit up to RecentListMaxLimit,
// clamps a larger one, and its cursors walk every item exactly once.
func TestQSDM20ListRoutesDefaultPageAndMax(t *testing.T) {
	if QSDM20ListDefaultLimit != 200 {
		t.Fatalf("default page = %d, want 200", QSDM20ListDefaultLimit)
	}
	n := RecentListMaxLimit + 250
	SetQSDM20StateProvider(qsdm20PageProvider{n: n})
	t.Cleanup(func() { SetQSDM20StateProvider(nil) })
	h := &Handlers{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/qsdm20/tokens", h.QSDM20TokensHandler)
	mux.HandleFunc("/api/v1/qsdm20/tokens/", h.QSDM20TokenRouteHandler)
	mux.HandleFunc("/api/v1/qsdm20/balances/", h.QSDM20BalancesHandler)

	type page struct {
		items  int
		cursor string
		more   bool
	}
	get := func(path string) page {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		var body struct {
			Tokens     []json.RawMessage `json:"tokens"`
			Holders    []json.RawMessage `json:"holders"`
			Balances   []json.RawMessage `json:"balances"`
			NextCursor string            `json:"next_cursor"`
			HasMore    bool              `json:"has_more"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return page{len(body.Tokens) + len(body.Holders) + len(body.Balances), body.NextCursor, body.HasMore}
	}
	routes := map[string]string{
		"tokens":   "/api/v1/qsdm20/tokens",
		"holders":  "/api/v1/qsdm20/tokens/" + pageHex('a', 1) + "/holders",
		"balances": "/api/v1/qsdm20/balances/" + pageHex('d', 1),
	}
	for name, base := range routes {
		if p := get(base); p.items != 200 || !p.more || p.cursor == "" {
			t.Fatalf("%s default: %+v", name, p)
		}
		if p := get(base + "?limit=7"); p.items != 7 || !p.more {
			t.Fatalf("%s limit=7: %+v", name, p)
		}
		if p := get(base + "?limit=" + strconv.Itoa(RecentListMaxLimit)); p.items != RecentListMaxLimit || !p.more {
			t.Fatalf("%s limit=max: %+v", name, p)
		}
		if p := get(base + "?limit=" + strconv.Itoa(n)); p.items != RecentListMaxLimit || !p.more {
			t.Fatalf("%s limit above max must clamp: %+v", name, p)
		}
		seen, path, pages := 0, base, 0
		for {
			p := get(path)
			seen += p.items
			pages++
			if !p.more {
				break
			}
			path = base + "?cursor=" + p.cursor
		}
		if seen != n || pages != (n+199)/200 {
			t.Fatalf("%s: walked %d items in %d pages, want %d in %d", name, seen, pages, n, (n+199)/200)
		}
	}
}
