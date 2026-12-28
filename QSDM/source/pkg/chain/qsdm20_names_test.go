package chain

// Tests of the QSDM-20 name rule (qsdm20_names.go): the two keys, every
// example the owner insists on, the lookup against the state after applies
// and undo, and panic-freedom on any input.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// namesStore returns a token store holding one token per (symbol, name), with
// ids "tok-<symbol>". The tokens are put straight into the map: the name rule
// reads only id, symbol and name.
func namesStore(pairs ...[2]string) *QSDM20StateStore {
	s := NewQSDM20StateStore()
	for _, p := range pairs {
		id := "tok-" + p[0]
		s.tokens[id] = &qsdm20Token{id: id, symbol: p[0], name: p[1]}
	}
	return s
}

// namesCheck is the whole rule for a create against a store: the stateless
// half, then the state.
func namesCheck(s *QSDM20StateStore, symbol, name string) error {
	if err := CheckQSDM20NameRule(symbol, name); err != nil {
		return err
	}
	return s.qsdm20NameTaken(symbol, name)
}

func namesWant(t *testing.T, what string, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Errorf("%s: refused with %q, want allowed", what, err)
	case want != "" && err == nil:
		t.Errorf("%s: allowed, want %q", what, want)
	case want != "" && err.Error() != want:
		t.Errorf("%s: refused with %q, want %q", what, err, want)
	case want != "" && !errors.Is(err, ErrQSDM20NameRule):
		t.Errorf("%s: %v is not ErrQSDM20NameRule", what, err)
	}
}

func TestQSDM20NameKeys(t *testing.T) {
	for _, c := range []struct{ in, k1, k2 string }{
		{"Ball", "BALL", "BA11"},
		{"B.A-L&L 'x'", "BALLX", "BALLX"},
		{"Gold Coin", "GOLDCOIN", "GO1DCOIN"},
		{"Gold", "GOLD", "GO1D"},
		{"GoId", "GOID", "GO1D"},
		{"G0ld", "G0LD", "GO1D"},
		{"BaII", "BAII", "BA11"},
		{"BALL", "BALL", "BALL"},
		{"BAIL", "BAIL", "BA1L"},
		{"bail", "BAIL", "BAI1"},
		{"Q5DM", "Q5DM", "QSDM"},
		{"s5S b8B o0O", "S5SB8BO0O", "SSSBBBOOO"},
		{"L", "L", "L"},
		{"i", "I", "I"},
		{"BOND", "BOND", "BOND"},
		{"8OND", "8OND", "BOND"},
		{"CeII", "CEII", "CE11"},
		{"Café", "CAF", "CAF"},
		{"...", "", ""},
		{"", "", ""},
	} {
		if got := qsdm20K1(c.in); got != c.k1 {
			t.Errorf("K1(%q) = %q, want %q", c.in, got, c.k1)
		}
		if got := qsdm20K2(c.in); got != c.k2 {
			t.Errorf("K2(%q) = %q, want %q", c.in, got, c.k2)
		}
	}
}

// Every example of the owner's rule (2026-12-05).
func TestQSDM20NameRuleOwnerExamples(t *testing.T) {
	// BAIL is allowed when BALL exists: BALL/BAIL, "BALL Token"/"BAIL Token"
	// and ball/bail all pass.
	t.Run("BAIL is allowed when BALL exists", func(t *testing.T) {
		s := namesStore([2]string{"BALL", "BALL Token"}, [2]string{"BALLS", "ball"})
		namesWant(t, "BAIL / BAIL Token", namesCheck(s, "BAIL", "BAIL Token"), "")
		namesWant(t, "BAILS / bail", namesCheck(s, "BAILS", "bail"), "")
		for _, p := range [][2]string{{"BALL", "BAIL"}, {"BALL Token", "BAIL Token"}, {"ball", "bail"}} {
			if qsdm20SameLook(p[1], p[0]) || qsdm20SameLook(p[0], p[1]) {
				t.Errorf("%q and %q look the same", p[0], p[1])
			}
		}
	})

	// Taken: Gold/GoId/G0ld (K2 GO1D), Ball/BaII (BA11), Ball/BALL (K1),
	// BOND/8OND.
	t.Run("taken", func(t *testing.T) {
		gold := []string{"Gold", "GoId", "G0ld"}
		for _, have := range gold {
			for _, give := range gold {
				s := namesStore([2]string{"GOLD", have})
				namesWant(t, give+" after "+have, namesCheck(s, "OTHER", give),
					"name looks the same as token tok-GOLD's name "+have)
			}
		}
		for _, p := range [][2]string{{"Ball", "BaII"}, {"BaII", "Ball"}, {"Ball", "BALL"}, {"BALL", "Ball"}} {
			s := namesStore([2]string{"BALL", p[0]})
			namesWant(t, p[1]+" after "+p[0], namesCheck(s, "OTHER", p[1]),
				"name looks the same as token tok-BALL's name "+p[0])
		}
		for _, p := range [][2]string{{"BOND", "8OND"}, {"8OND", "BOND"}, {"GOLD", "G0LD"}, {"BALL", "BALL"}} {
			s := namesStore([2]string{p[0], "Some name"})
			namesWant(t, "symbol "+p[1]+" after "+p[0], namesCheck(s, p[1], "Other name"),
				"symbol looks the same as token tok-"+p[0]+"'s symbol "+p[0])
		}
		// A symbol is compared only with symbols, a name only with names.
		s := namesStore([2]string{"GOLD", "Ball"})
		namesWant(t, "symbol BALL beside name Ball", namesCheck(s, "BALL", "Gold"), "")
		// The symbol is named before the name.
		s = namesStore([2]string{"GOLD", "Gold"})
		namesWant(t, "both taken", namesCheck(s, "G0LD", "Gold"), "symbol looks the same as token tok-GOLD's symbol GOLD")
	})

	// Reserved: Q5DM, CE11, CeII, "cell coin", Gold-Cell, C.E.L.L.
	t.Run("reserved", func(t *testing.T) {
		for _, sym := range []string{"CELL", "QSDM", "Q5DM", "CE11"} {
			namesWant(t, "symbol "+sym, CheckQSDM20NameRule(sym, "Fine"), QSDM20ReservedText)
		}
		for _, name := range []string{"Q5DM", "CE11", "CeII", "cell coin", "Gold-Cell", "C.E.L.L.", "Cell", "cell",
			"My QSDM", "gold-cell", "o'qsdm", "a&CE11", "Q.S.D.M", "cell.coin", "QSDM", "q s d m"} {
			namesWant(t, "name "+name, CheckQSDM20NameRule("FINE", name), QSDM20ReservedText)
		}
	})

	// Allowed: Cello, Excellent, QSDMX, Cells, 0SDM.
	t.Run("allowed", func(t *testing.T) {
		for _, name := range []string{"Cello", "Excellent", "QSDMX", "Cells", "0SDM", "Cellar", "Ceiling", "CEIL",
			"Gold", "Tide Coin", "Captain's Gold", "R&D Labs", "Blue-Fin 2", "Mr. Smith", "- 1 -"} {
			namesWant(t, "name "+name, CheckQSDM20NameRule("FINE", name), "")
		}
		for _, sym := range []string{"CELLO", "QSDMX", "CELLS", "0SDM", "CEIL", "QSDM2", "X"} {
			namesWant(t, "symbol "+sym, CheckQSDM20NameRule(sym, "Fine"), "")
		}
	})

	// Refused: Café, a typographic apostrophe, U+200B, 49 characters, "...".
	t.Run("refused", func(t *testing.T) {
		for _, c := range []struct{ name, want string }{
			{"Café", QSDM20NameCharsText},
			{"Gold’s", QSDM20NameCharsText},
			{"Gold​", QSDM20NameCharsText},
			{"Gold!", QSDM20NameCharsText},
			{"Gold_Coin", QSDM20NameCharsText},
			{"Gold\tCoin", QSDM20NameCharsText},
			{"ＧＯＬＤ", QSDM20NameCharsText},
			{"Gоld", QSDM20NameCharsText}, // Cyrillic о
			{strings.Repeat("x", 49), QSDM20NameLengthText},
			{strings.Repeat("é", 49), QSDM20NameCharsText},
			{"", QSDM20NameLengthText},
			{"...", QSDM20NameLetterText},
			{"'-.", QSDM20NameLetterText},
			{" ", QSDM20NameLetterText},
		} {
			namesWant(t, fmt.Sprintf("name %q", c.name), CheckQSDM20NameRule("FINE", c.name), c.want)
		}
		namesWant(t, "48 characters", CheckQSDM20NameRule("FINE", strings.Repeat("x", 48)), "")
		namesWant(t, "every allowed character", CheckQSDM20NameRule("FINE", "Az09 .-&'"), "")
	})
}

// The lookup follows the state (its index catches up): right after an apply and
// after RestoreFromChainReplay, the node's undo and replay path.
func TestQSDM20NameTakenFollowsTheState(t *testing.T) {
	setQSDM20ActivationForTest(t, 1)
	s := NewQSDM20StateStore()
	before := s.ChainReplayClone()
	w := newQSDM20Wallet(t)
	create := w.signedTx(t, 0, QSDM20MinFeeDust, qsdm20Create("GOLD", "Gold", 0, "10", "10", QSDM20MintNone, ""))
	if err := s.qsdm20NameTaken("G0LD", "Other"); err != nil {
		t.Fatalf("empty state: %v", err)
	}
	if err := s.ApplyHistoricalTx(create, 1); err != nil {
		t.Fatal(err)
	}
	id := QSDM20TokenID(w.address, 0)
	namesWant(t, "after the apply", s.qsdm20NameTaken("G0LD", "Other"), "symbol looks the same as token "+id+"'s symbol GOLD")
	namesWant(t, "after the apply, name", s.qsdm20NameTaken("OTHER", "GoId"), "name looks the same as token "+id+"'s name Gold")
	after := s.ChainReplayClone()
	if err := s.RestoreFromChainReplay(before); err != nil {
		t.Fatal(err)
	}
	namesWant(t, "after the undo", s.qsdm20NameTaken("G0LD", "GoId"), "")
	if err := s.RestoreFromChainReplay(after); err != nil {
		t.Fatal(err)
	}
	namesWant(t, "after the redo", s.qsdm20NameTaken("G0LD", "Other"), "symbol looks the same as token "+id+"'s symbol GOLD")
	var nilStore *QSDM20StateStore
	if err := nilStore.qsdm20NameTaken("GOLD", "Gold"); err != nil {
		t.Fatalf("a nil store takes nothing: %v", err)
	}
	// Several matches: the lowest token id is named.
	m := namesStore([2]string{"GOLD", "a"}, [2]string{"G0LD", "b"}, [2]string{"GOID", "c"})
	namesWant(t, "lowest id", m.qsdm20NameTaken("G0LD", "z"), "symbol looks the same as token tok-G0LD's symbol G0LD")
}

// The conflict keys: K1 and K2 of the symbol and of the name, from the
// activation height, for creates only.
func TestQSDM20NameConflictKeys(t *testing.T) {
	w := newQSDM20Wallet(t)
	create := qsdm20UnsignedTx(t, w.address, 0, QSDM20MinFeeDust, qsdm20Create("GOLD", "Gold Coin", 0, "1", "1", QSDM20MintNone, ""))
	transfer := qsdm20UnsignedTx(t, w.address, 1, QSDM20MinFeeDust, qsdm20Transfer(strings.Repeat("a", 64), w.address, "1"))
	at := func(h uint64) func() (uint64, bool) { return func() (uint64, bool) { return h, true } }

	setQSDM20ActivationForTest(t, 0)
	if keys := QSDM20NameConflictKeys(at(5))(create); keys != nil {
		t.Fatalf("switched off: keys %v", keys)
	}
	setQSDM20ActivationForTest(t, 5)
	if keys := QSDM20NameConflictKeys(at(4))(create); keys != nil {
		t.Fatalf("below the activation height: keys %v", keys)
	}
	want := []string{"qsdm20/symbol/k1:GOLD", "qsdm20/symbol/k2:GOLD", "qsdm20/name/k1:GOLDCOIN", "qsdm20/name/k2:GO1DCOIN"}
	if keys := QSDM20NameConflictKeys(at(5))(create); fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("keys %v, want %v", keys, want)
	}
	for _, tx := range []*mempool.Tx{nil, transfer, {ContractID: QSDM20ContractID, Payload: []byte("{")}, {ID: "x"}} {
		if keys := QSDM20NameConflictKeys(at(5))(tx); keys != nil {
			t.Fatalf("keys %v for %+v", keys, tx)
		}
	}
	if keys := QSDM20NameConflictKeys(nil)(create); keys != nil {
		t.Fatalf("no height source: keys %v", keys)
	}
}

// Every new path is panic-free on any input: random names and payloads, nil
// transactions, nil stores and sources.
func TestQSDM20NameRuleIsPanicFree(t *testing.T) {
	setQSDM20ActivationForTest(t, 1)
	rng := rand.New(rand.NewSource(20261205))
	alphabet := []byte("Aa0Il1Oo5Ss8Bb .-&'\x00\xff\xc3\xa9’​")
	random := func() string {
		b := make([]byte, rng.Intn(70))
		for i := range b {
			b[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(b)
	}
	at := func() (uint64, bool) { return 2, true }
	store := namesStore([2]string{"GOLD", "Gold"})
	layer := QSDM20NameAdmissionChecker(at, func() *QSDM20StateStore { return store }, nil)
	keys := QSDM20NameConflictKeys(at)
	scope := &qsdm20NameScope{active: true, height: 2, tokens: store}
	for i := 0; i < 5000; i++ {
		sym, name := random(), random()
		_ = CheckQSDM20NameRule(sym, name)
		_ = store.qsdm20NameTaken(sym, name)
		_ = qsdm20SameLook(sym, name)
		payload := []byte(random())
		if i%2 == 0 {
			payload, _ = json.Marshal(qsdm20Create(sym, name, 0, "1", "1", QSDM20MintNone, ""))
		}
		tx := &mempool.Tx{ID: random(), Sender: random(), ContractID: QSDM20ContractID, Payload: payload}
		_ = layer(tx)
		_ = keys(tx)
		_ = scope.check(tx)
		scope.include(tx)
	}
	for _, tx := range []*mempool.Tx{nil, {}, {ContractID: QSDM20ContractID}} {
		_ = layer(tx)
		_ = keys(tx)
		_ = scope.check(tx)
		scope.include(tx)
		_ = QSDM20NameAdmissionChecker(nil, nil, nil)(tx)
		_ = QSDM20NameAdmissionChecker(at, func() *QSDM20StateStore { return nil }, nil)(tx)
		var nilScope *qsdm20NameScope
		_ = nilScope.check(tx)
		nilScope.include(tx)
		(&qsdm20NameScope{active: true}).include(tx)
		_ = (&qsdm20NameScope{active: true}).check(tx)
	}
}
