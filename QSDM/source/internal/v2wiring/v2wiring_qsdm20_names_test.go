package v2wiring_test

// The QSDM-20 name rule on every way a token create can reach the pool Wire
// configures: the submit route and the pool's Add, AddCapped and
// AddCappedFrom (what every internal submitter calls) refuse it against the
// state and against the pool; TxValidator.ValidateAndAdd and transaction
// gossip (GossipValidator.HandleIncoming, which the gossip ingress calls)
// take no token transaction at all. ReinstallAdmissionGate (what main()
// calls) keeps the rule.

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/v2wiring"
	"github.com/blackbeardONE/QSDM/pkg/api"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

func namesWireCreate(symbol, name string) chain.QSDM20Action {
	return chain.QSDM20Action{Action: chain.QSDM20ActionCreate, Symbol: symbol, Name: name,
		Decimals: chain.QSDM20Decimals(0), MaxSupply: "10", InitialSupply: "10", Mint: chain.QSDM20MintNone}
}

func TestWire_QSDM20NameRuleOnEveryEntryPoint(t *testing.T) {
	r := buildRig(t, 20)
	prev := chain.QSDM20ActivationHeight()
	t.Cleanup(func() {
		chain.SetQSDM20ActivationHeight(prev)
		api.SetQSDM20Mempool(nil)
		api.SetQSDM20StateProvider(nil)
		api.SetQSDM20TxChecker(nil)
	})
	// Seal block 0 so the next block is 1, then switch tokens on from 1.
	if err := r.pool.Add(&mempool.Tx{ID: "names-plain", Sender: tAlice, Recipient: "bob", Amount: 1, Fee: 0.001, Nonce: 0}); err != nil {
		t.Fatal(err)
	}
	produce(t, r)
	chain.SetQSDM20ActivationHeight(1)

	issuer := newQSDM20WireWallet(t)
	r.accounts.Credit(issuer.address, 1)
	if err := r.pool.Add(issuer.tx(t, 0, namesWireCreate("GOLD", "Gold"))); err != nil {
		t.Fatal(err)
	}
	produce(t, r)
	gold := chain.QSDM20TokenID(issuer.address, 0)
	if _, ok := r.w.QSDM20State.Token(gold); !ok {
		t.Fatal("GOLD was not created")
	}
	symbolTaken := "symbol looks the same as token " + gold + "'s symbol GOLD"
	nameTaken := "name looks the same as token " + gold + "'s name Gold"

	fresh := func() qsdm20WireWallet {
		w := newQSDM20WireWallet(t)
		r.accounts.Credit(w.address, 1)
		return w
	}
	h := &api.Handlers{}
	route := func(w qsdm20WireWallet, a chain.QSDM20Action) (int, string) {
		t.Helper()
		tx := w.tx(t, 0, a)
		req := api.QSDM20SubmitRequest{Sender: w.address, Nonce: 0, FeeDust: chain.QSDM20MinFeeDust, Payload: a,
			PublicKey: tx.PublicKey, Signature: tx.Signature}
		raw, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		h.QSDM20SubmitHandler(rec, httptest.NewRequest(http.MethodPost, "/api/v1/qsdm20/submit", bytes.NewReader(raw)))
		var body struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body.Message
	}
	txv := chain.NewTxValidator(r.accounts)
	gossip := chain.NewGossipValidator(nil, txv, chain.DefaultGossipValidationConfig())
	ways := map[string]func(*mempool.Tx) error{
		"Add":           r.pool.Add,
		"AddCapped":     func(tx *mempool.Tx) error { return r.pool.AddCapped(tx, api.QSDM20MaxPendingTxs) },
		"AddCappedFrom": func(tx *mempool.Tx) error { return r.pool.AddCappedFrom(tx, api.QSDM20MaxPendingTxs, "127.0.0.7", 4) },
	}

	check := func(stage string) {
		t.Helper()
		// Against the state.
		for _, c := range []struct {
			a    chain.QSDM20Action
			want string
		}{
			{namesWireCreate("G0LD", "Other"), symbolTaken},
			{namesWireCreate("OTHER", "GoId"), nameTaken},
			{namesWireCreate("CELL", "Fine"), chain.QSDM20ReservedText},
			{namesWireCreate("FINE", "Gold-Cell"), chain.QSDM20ReservedText},
			{namesWireCreate("FINE", "Café"), chain.QSDM20NameCharsText},
			{namesWireCreate("FINE", "..."), chain.QSDM20NameLetterText},
		} {
			if code, msg := route(fresh(), c.a); code != http.StatusUnprocessableEntity || msg != c.want {
				t.Errorf("%s: route %s %q: %d %q, want 422 %q", stage, c.a.Symbol, c.a.Name, code, msg, c.want)
			}
			for way, add := range ways {
				err := add(fresh().tx(t, 0, c.a))
				if !errors.Is(err, chain.ErrQSDM20NameRule) || err.Error() != c.want {
					t.Errorf("%s: %s %s %q: %v, want %q", stage, way, c.a.Symbol, c.a.Name, err, c.want)
				}
			}
			verdict, err := gossip.HandleIncoming(r.pool, &chain.SignedTx{Tx: fresh().tx(t, 0, c.a)})
			if verdict != chain.GossipRejected || !errors.Is(err, chain.ErrGossipContractFamily) {
				t.Errorf("%s: gossip %s: %s %v, want rejected for its family", stage, c.a.Symbol, verdict, err)
			}
			if err := txv.ValidateAndAdd(r.pool, fresh().tx(t, 0, c.a)); err == nil {
				t.Errorf("%s: ValidateAndAdd took a token transaction", stage)
			}
		}
		if n := r.pool.Size(); n != 0 {
			t.Fatalf("%s: %d refused creates are pending", stage, n)
		}

		// Against the pool: SILVER<stage> waits.
		silver := fresh()
		if code, msg := route(silver, namesWireCreate("SILVER"+stage, "Silver "+stage)); code != http.StatusOK {
			t.Fatalf("%s: SILVER: %d %q", stage, code, msg)
		}
		if code, msg := route(fresh(), namesWireCreate("S1LVER"+stage, "Other")); code != http.StatusUnprocessableEntity || msg != chain.QSDM20NameWaitingText {
			t.Errorf("%s: route while SILVER waits: %d %q", stage, code, msg)
		}
		for way, add := range ways {
			if err := add(fresh().tx(t, 0, namesWireCreate("OTHER", "SiIver "+stage))); !errors.Is(err, mempool.ErrConflictPending) {
				t.Errorf("%s: %s while SILVER waits: %v, want ErrConflictPending", stage, way, err)
			}
		}
		// Once SILVER is in a block, the state refuses the same names.
		produce(t, r)
		if code, msg := route(fresh(), namesWireCreate("S1LVER"+stage, "Other")); code != http.StatusUnprocessableEntity ||
			msg != "symbol looks the same as token "+chain.QSDM20TokenID(silver.address, 0)+"'s symbol SILVER"+stage {
			t.Errorf("%s: route after SILVER's block: %d %q", stage, code, msg)
		}
		// An honest create still goes in.
		ok := fresh()
		if code, msg := route(ok, namesWireCreate("OK"+stage, "Fine "+stage)); code != http.StatusOK {
			t.Fatalf("%s: an honest create: %d %q", stage, code, msg)
		}
		produce(t, r)
	}
	check("A")

	// main() reinstalls the admission gate after Wire; the rule stays.
	v2wiring.ReinstallAdmissionGate(r.pool, nil)
	check("B")
}
