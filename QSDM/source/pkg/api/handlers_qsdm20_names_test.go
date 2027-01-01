package api

// The token submit route answers the QSDM-20 name rule's refusals (the
// mempool's name layers, chain/qsdm20_names.go) with 422 and the rule's plain
// texts, in the route's error format.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

func namesAction(symbol, name string) chain.QSDM20Action {
	return chain.QSDM20Action{Action: chain.QSDM20ActionCreate, Symbol: symbol, Name: name,
		Decimals: chain.QSDM20Decimals(0), MaxSupply: "10", InitialSupply: "10", Mint: chain.QSDM20MintNone}
}

func TestQSDM20SubmitAnswersTheNameRule(t *testing.T) {
	r := newQSDM20APIRig(t, 1)
	// The layers v2wiring.Wire installs on the pool.
	r.pool.SetAdmissionChecker(chain.QSDM20NameAdmissionChecker(r.aware.NextBlockHeight, r.aware.QSDM20StateStore,
		chain.QSDM20AdmissionChecker(r.aware.NextBlockHeight, nil)))
	r.pool.SetConflictKeys(chain.QSDM20NameConflictKeys(r.aware.NextBlockHeight))

	alice := r.wallet(1)
	r.send(alice, namesAction("GOLD", "Gold"))
	gold := chain.QSDM20TokenID(alice.address, 0)

	refused := func(symbol, name, want string) {
		t.Helper()
		w := r.wallet(1)
		rec := r.submit(w.request(t, 0, chain.QSDM20MinFeeDust, namesAction(symbol, name)))
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s %q: %d %s", symbol, name, rec.Code, rec.Body.String())
		}
		if rec.Code != http.StatusUnprocessableEntity || len(body) != 3 || body["error"] != "Unprocessable Entity" ||
			body["message"] != want || body["status"] != float64(422) || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s %q: %d %s, want 422 %q", symbol, name, rec.Code, rec.Body.String(), want)
		}
	}
	refused("G0LD", "Other", "symbol looks the same as token "+gold+"'s symbol GOLD")
	refused("OTHER", "GoId", "name looks the same as token "+gold+"'s name Gold")
	refused("Q5DM", "Fine", "CELL and QSDM are reserved")
	refused("FINE", "Gold-Cell", "CELL and QSDM are reserved")
	refused("FINE", "Café", "name may use only A-Z, a-z, 0-9, spaces and . - & '")
	refused("FINE", "...", "a name needs at least one letter or digit")
	if r.pool.Size() != 0 {
		t.Fatalf("refused creates took %d pool slots", r.pool.Size())
	}

	// A create that looks the same as one already waiting.
	carol := r.wallet(1)
	if rec := r.submit(carol.request(t, 0, chain.QSDM20MinFeeDust, namesAction("SILVER", "Silver"))); rec.Code != http.StatusOK {
		t.Fatalf("SILVER: %d %s", rec.Code, rec.Body.String())
	}
	refused("S1LVER", "Other", "a token with a symbol or name that looks the same is already waiting")
	refused("OTHER", "silver", "a token with a symbol or name that looks the same is already waiting")
	if r.pool.Size() != 1 {
		t.Fatalf("pool size %d, want SILVER alone", r.pool.Size())
	}
	// BAIL is allowed when BALL exists.
	r.send(r.wallet(1), namesAction("BALL", "BALL Token"))
	if rec := r.submit(r.wallet(1).request(t, 0, chain.QSDM20MinFeeDust, namesAction("BAIL", "BAIL Token"))); rec.Code != http.StatusOK {
		t.Fatalf("BAIL beside BALL: %d %s", rec.Code, rec.Body.String())
	}
}
