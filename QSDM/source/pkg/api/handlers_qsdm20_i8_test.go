package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// Above QSDM20MaxPendingTxs pending token transactions the submit route
// answers 503 at once, with exactly the body qsdm20QueueFull503 ("busy, try
// again later"); the pool stays as it was.
func TestQSDM20SubmitTokenQueueFull503(t *testing.T) {
	if QSDM20MaxPendingTxs != 960 {
		t.Fatalf("QSDM20MaxPendingTxs = %d, want 960", QSDM20MaxPendingTxs)
	}
	r := newQSDM20APIRig(t, 1)
	alice := r.wallet(1)
	// The route's pool: a plain one, filled straight with token txs.
	p := mempool.New(mempool.DefaultConfig())
	SetQSDM20Mempool(p)
	for i := 0; i < QSDM20MaxPendingTxs; i++ {
		filler := &mempool.Tx{ID: fmt.Sprintf("filler-%03d", i), Sender: fmt.Sprintf("%064x", i),
			Fee: chain.DustToCell(chain.QSDM20MinFeeDust), ContractID: chain.QSDM20ContractID}
		if err := p.Add(filler); err != nil {
			t.Fatal(err)
		}
	}
	req := alice.request(t, 0, chain.QSDM20MinFeeDust, createAction("FULL", "100", "100", chain.QSDM20MintNone, ""))
	tx, err := QSDM20TxFromRequest(req)
	if err != nil {
		t.Fatal(err)
	}

	rec := r.submit(req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("submit on a full token queue: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != qsdm20QueueFull503 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("503 body %q (Content-Type %q), want exactly %q", rec.Body.String(), rec.Header().Get("Content-Type"), qsdm20QueueFull503)
	}
	if _, ok := p.Get(tx.ID); ok || p.Size() != QSDM20MaxPendingTxs {
		t.Fatalf("the refused tx reached the pool (size %d)", p.Size())
	}

	// One slot frees: the same body is admitted, then it is a duplicate.
	if !p.Remove("filler-000") {
		t.Fatal("remove filler")
	}
	for _, want := range []string{"submitted", "duplicate"} {
		rec := r.submit(req)
		var resp QSDM20SubmitResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.MempoolStatus != want || resp.TxID != tx.ID {
			t.Fatalf("submit, want %s: %d %s", want, rec.Code, rec.Body.String())
		}
	}
	if p.Size() != QSDM20MaxPendingTxs {
		t.Fatalf("pool size %d, want %d", p.Size(), QSDM20MaxPendingTxs)
	}
}

// A full mempool is busy too: when the pool holds MaxSize transactions and
// the token transaction does not pay more than the cheapest of them
// (mempool.ErrMempoolFull), the route answers exactly the busy 503 and the
// pool stays as it was. Paying more than the cheapest, the same submit gets
// in, as the pool evicts that one.
func TestQSDM20SubmitFullPool503(t *testing.T) {
	r := newQSDM20APIRig(t, 1)
	alice := r.wallet(1)
	req := alice.request(t, 0, chain.QSDM20MinFeeDust, createAction("POOL", "100", "100", chain.QSDM20MintNone, ""))
	tx, err := QSDM20TxFromRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	poolOfOne := func(fee float64) (*mempool.Mempool, *mempool.Tx) {
		p := mempool.New(mempool.Config{MaxSize: 1})
		held := &mempool.Tx{ID: "held", Sender: "held-sender", Recipient: "held-sink", Amount: 1, Fee: fee}
		if err := p.Add(held); err != nil {
			t.Fatal(err)
		}
		SetQSDM20Mempool(p)
		return p, held
	}

	p, richer := poolOfOne(chain.DustToCell(chain.QSDM20MinFeeDust + 1))
	rec := r.submit(req)
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != qsdm20QueueFull503 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("submit on a full pool: %d %q (Content-Type %q), want exactly %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"), qsdm20QueueFull503)
	}
	if got, ok := p.Get(richer.ID); !ok || got != richer || p.Size() != 1 {
		t.Fatalf("the full pool changed (size %d)", p.Size())
	}
	if _, ok := p.Get(tx.ID); ok {
		t.Fatal("the refused tx reached the pool")
	}

	p, cheaper := poolOfOne(0)
	rec = r.submit(req)
	var resp QSDM20SubmitResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.MempoolStatus != "submitted" || resp.TxID != tx.ID {
		t.Fatalf("submit paying more than the cheapest: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := p.Get(cheaper.ID); ok || p.Size() != 1 {
		t.Fatalf("the cheaper tx was not evicted (size %d)", p.Size())
	}
	if got, ok := p.Get(tx.ID); !ok || got.ID != tx.ID {
		t.Fatal("the admitted tx is not pending")
	}
}

// qsdm20QueueFull503 is the whole body of the token route's 503, for a full
// queue and for a full address alike: the owner's "busy, try again later"
// (writeErrorResponse's JSON, ended by the encoder's newline).
const qsdm20QueueFull503 = `{"error":"Service Unavailable","message":"busy, try again later","status":503}` + "\n"

// qsdm20SubmitFrom posts body to the token route as a connection from
// remote (host:port), with optional header name, value pairs.
func qsdm20SubmitFrom(mux http.Handler, remote string, body []byte, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, qsdm20SubmitPath, bytes.NewReader(body))
	req.RemoteAddr = remote
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// qsdm20Creates returns n signed creates from n funded wallets, their
// bodies and their tx IDs.
func qsdm20Creates(t *testing.T, r *qsdm20APIRig, n int, symbol string) ([][]byte, []string) {
	t.Helper()
	bodies, ids := make([][]byte, n), make([]string, n)
	for i := range bodies {
		req := r.wallet(1).request(t, 0, chain.QSDM20MinFeeDust, createAction(fmt.Sprintf("%s%d", symbol, i), "10", "10", chain.QSDM20MintNone, ""))
		tx, err := QSDM20TxFromRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		if bodies[i], err = json.Marshal(req); err != nil {
			t.Fatal(err)
		}
		ids[i] = tx.ID
	}
	return bodies, ids
}

// QSDM20MaxPendingTxsPerAddress: at most
// QSDM20MaxPendingTxsPerAddress token transactions may wait from one client
// address, whatever its source port and whatever forwarding headers it
// sends. The next one gets the full-queue 503 and the pool stays as it was;
// a resubmit of a pending one is still 200 "duplicate"; another address is
// admitted; once one of them leaves the pool the address is admitted again.
func TestQSDM20SubmitPerAddressCap503(t *testing.T) {
	if QSDM20MaxPendingTxsPerAddress != 4 {
		t.Fatalf("QSDM20MaxPendingTxsPerAddress = %d, want 4", QSDM20MaxPendingTxsPerAddress)
	}
	withTrustedProxy(t, false) // the core behind nginx: RemoteAddr is the visitor's 127.b.c.d bind
	r := newQSDM20APIRig(t, 1)
	const visitor, other = "127.18.52.86", "127.40.7.200"
	n := QSDM20MaxPendingTxsPerAddress
	bodies, ids := qsdm20Creates(t, r, n+3, "ADDR")
	port := 40000
	from := func(addr string, body []byte, header ...string) *httptest.ResponseRecorder {
		port++ // a new connection, a new source port
		return qsdm20SubmitFrom(r.mux, fmt.Sprintf("%s:%d", addr, port), body, header...)
	}
	accepted := func(what string, rec *httptest.ResponseRecorder, want, id string) {
		t.Helper()
		var resp QSDM20SubmitResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.MempoolStatus != want || resp.TxID != id {
			t.Fatalf("%s: %d %s, want 200 %s", what, rec.Code, rec.Body.String(), want)
		}
	}
	refused := func(what string, rec *httptest.ResponseRecorder, id string, size int) {
		t.Helper()
		if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != qsdm20QueueFull503 {
			t.Fatalf("%s: %d %q, want the full-queue 503", what, rec.Code, rec.Body.String())
		}
		if _, ok := r.pool.Get(id); ok || r.pool.Size() != size {
			t.Fatalf("%s: the refused tx reached the pool (size %d, want %d)", what, r.pool.Size(), size)
		}
	}
	for i := 0; i < n; i++ {
		accepted(fmt.Sprintf("send %d from the visitor", i+1), from(visitor, bodies[i]), "submitted", ids[i])
	}
	for _, header := range [][]string{nil, {"X-Real-IP", "198.51.100.1"}, {"X-Forwarded-For", "198.51.100.2"}} {
		refused(fmt.Sprintf("send %d from the visitor %v", n+1, header), from(visitor, bodies[n], header...), ids[n], n)
	}
	accepted("a resubmit from the full visitor", from(visitor, bodies[0]), "duplicate", ids[0])
	accepted("another address", from(other, bodies[n+1]), "submitted", ids[n+1])

	// One of the visitor's leaves the pool in a block: the visitor gets a slot.
	r.commit(ids[1])
	accepted("the visitor after one left", from(visitor, bodies[n]), "submitted", ids[n])
	refused("the visitor full again", from(visitor, bodies[n+2]), ids[n+2], n+1)

	// The full-queue 503 is the same body.
	p := mempool.New(mempool.DefaultConfig())
	SetQSDM20Mempool(p)
	for i := 0; i < QSDM20MaxPendingTxs; i++ {
		if err := p.Add(&mempool.Tx{ID: fmt.Sprintf("filler-%03d", i), Sender: fmt.Sprintf("%064x", i),
			Fee: chain.DustToCell(chain.QSDM20MinFeeDust), ContractID: chain.QSDM20ContractID}); err != nil {
			t.Fatal(err)
		}
	}
	rec := from("127.9.9.9", bodies[n+2])
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != qsdm20QueueFull503 {
		t.Fatalf("full queue: %d %q", rec.Code, rec.Body.String())
	}
}

// The address is clientIP(r), the identity the per-visitor rate limit uses:
// with proxy headers trusted (QSDM_TRUST_PROXY_HEADERS), X-Real-IP.
func TestQSDM20SubmitPerAddressIsTheRateLimitIdentity(t *testing.T) {
	withTrustedProxy(t, true)
	r := newQSDM20APIRig(t, 1)
	n := QSDM20MaxPendingTxsPerAddress
	bodies, ids := qsdm20Creates(t, r, n+2, "PROXY")
	const proxy = "10.0.0.1:44444"
	for i := 0; i < n; i++ {
		if rec := qsdm20SubmitFrom(r.mux, proxy, bodies[i], "X-Real-IP", "198.51.100.7"); rec.Code != http.StatusOK {
			t.Fatalf("send %d: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	if rec := qsdm20SubmitFrom(r.mux, proxy, bodies[n], "X-Real-IP", "198.51.100.7"); rec.Code != http.StatusServiceUnavailable ||
		rec.Body.String() != qsdm20QueueFull503 {
		t.Fatalf("send %d from the same X-Real-IP: %d %q, want the busy 503", n+1, rec.Code, rec.Body.String())
	}
	if rec := qsdm20SubmitFrom(r.mux, proxy, bodies[n+1], "X-Real-IP", "198.51.100.8"); rec.Code != http.StatusOK {
		t.Fatalf("another X-Real-IP through the same proxy: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := r.pool.Get(ids[n]); ok || r.pool.Size() != n+1 {
		t.Fatalf("pool size %d, want %d", r.pool.Size(), n+1)
	}
}

// 64 concurrent submits from one address admit exactly
// QSDM20MaxPendingTxsPerAddress; every other one gets the 503.
func TestQSDM20SubmitPerAddressCapUnderConcurrency(t *testing.T) {
	withTrustedProxy(t, false)
	r := newQSDM20APIRig(t, 1)
	const callers = 64
	bodies, ids := qsdm20Creates(t, r, callers, "RACE")
	codes := make([]int, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range bodies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rec := qsdm20SubmitFrom(r.mux, fmt.Sprintf("127.18.52.86:%d", 50000+i), bodies[i])
			codes[i] = rec.Code
			if rec.Code == http.StatusServiceUnavailable && rec.Body.String() != qsdm20QueueFull503 {
				codes[i] = -1
			}
		}(i)
	}
	close(start)
	wg.Wait()
	admitted := 0
	for i, code := range codes {
		switch code {
		case http.StatusOK:
			admitted++
			if _, ok := r.pool.Get(ids[i]); !ok {
				t.Fatalf("submit %d answered 200 but is not pending", i)
			}
		case http.StatusServiceUnavailable:
		default:
			t.Fatalf("submit %d: %d, want 200 or the full-queue 503", i, code)
		}
	}
	if admitted != QSDM20MaxPendingTxsPerAddress || r.pool.Size() != QSDM20MaxPendingTxsPerAddress {
		t.Fatalf("admitted %d, pool size %d; want exactly %d", admitted, r.pool.Size(), QSDM20MaxPendingTxsPerAddress)
	}
}

// The reads report the token root computed last (at a seal or an append) and
// never compute it themselves.
func TestQSDM20ReadsServeLastComputedRoot(t *testing.T) {
	r := newQSDM20APIRig(t, 1)
	alice, bob := r.wallet(2), r.wallet(1)
	id := r.send(alice, createAction("ROOT", "1000", "600", chain.QSDM20MintIssuer, "")).Token
	r1 := r.tokens.StateRoot()
	// Applied as a block applies it, with no root computed after it.
	r.send(alice, chain.QSDM20Action{Action: chain.QSDM20ActionTransfer, Token: id, To: bob.address, Amount: "100"})

	reads := func() map[string]string {
		var list QSDM20TokensResponse
		r.getJSON("/api/v1/qsdm20/tokens", &list)
		var one QSDM20TokenResponse
		r.getJSON("/api/v1/qsdm20/tokens/"+id, &one)
		var holders QSDM20HoldersResponse
		r.getJSON("/api/v1/qsdm20/tokens/"+id+"/holders", &holders)
		var balances QSDM20BalancesResponse
		r.getJSON("/api/v1/qsdm20/balances/"+bob.address, &balances)
		if len(holders.Holders) != 2 || len(balances.Balances) != 1 || balances.Balances[0].Balance != "100" {
			t.Fatalf("reads do not show the live transfer: holders %+v balances %+v", holders.Holders, balances.Balances)
		}
		return map[string]string{"tokens": list.StateRoot, "token": one.StateRoot, "holders": holders.StateRoot, "balances": balances.StateRoot}
	}
	for route, got := range reads() {
		if got != r1 {
			t.Fatalf("%s: state_root %s, want the last computed root %s", route, got, r1)
		}
	}
	r2 := r.tokens.StateRoot()
	if r2 == r1 {
		t.Fatal("the transfer did not change the token root")
	}
	for route, got := range reads() {
		if got != r2 {
			t.Fatalf("%s: state_root %s after the next root %s", route, got, r2)
		}
	}
}
