package chain

// qsdm20_names.go: the name rule for new QSDM-20 tokens.
//
// Block-maker policy from the QSDM-20 activation height, not consensus. The
// rule refuses a create at admission (QSDM20NameAdmissionChecker and the
// pool's conflict keys, QSDM20NameConflictKeys) and leaves it out of every
// block ProduceBlockLead builds (qsdm20NameScope). ValidateQSDM20Action, the
// token applier and block validation do not look at it: a block made
// elsewhere that carries such a create is accepted and applied exactly as
// before. It becomes a consensus rule later, at a height announced well in
// advance.
//
// The rule:
//   - A name is 1 to 48 characters, each one of A-Z a-z 0-9, space, . - & and
//     ', with at least one letter or digit. A symbol keeps its field rule:
//     1 to 12 characters A-Z and 0-9.
//   - Two keys, both over the letters and digits only. K1 uppercases them, so
//     capitals, spaces and punctuation do not count. K2 maps each character
//     on its own case: small l, capital I and 1 become 1; O, o and 0 become
//     O; S, s and 5 become S; B, b and 8 become B; every other letter is
//     uppercased (capital L stays L, small i becomes I).
//   - Taken: K1 or K2 of the new symbol equals that key of an existing
//     token's symbol, or K1 or K2 of the new name equals that key of an
//     existing token's name. Existing means in the chain state, earlier in
//     the block being built and, at admission, a create already waiting in
//     the pool.
//   - Reserved, in any case: K1 is CELL or QSDM, or K2 is CELL, CE11 or QSDM,
//     for the symbol, the whole name, or any word of the name (words split on
//     space . - & and ').
//
// The launch form on blackbeard.finance mirrors it.
//
// Every function here is panic-free on any input: a panic in block building
// would halt the chain.

import (
	"errors"
	"fmt"
	"log"
	"reflect"
	"strings"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// The plain, stable texts of the name rule's refusals. The submit route
// answers them as they are.
const (
	QSDM20NameCharsText    = "name may use only A-Z, a-z, 0-9, spaces and . - & '"
	QSDM20NameLengthText   = "a name is 1 to 48 characters"
	QSDM20NameLetterText   = "a name needs at least one letter or digit"
	QSDM20ReservedText     = "CELL and QSDM are reserved"
	QSDM20NameWaitingText  = "a token with a symbol or name that looks the same is already waiting"
	qsdm20NameUncheckedTxt = "the name rule could not check this token"
)

// ErrQSDM20NameRule matches (errors.Is) every refusal of the name rule.
var ErrQSDM20NameRule = errors.New("chain: QSDM-20 name rule")

// QSDM20NameError is a refusal of the name rule. Its message is the plain
// text alone.
type QSDM20NameError struct{ msg string }

func (e *QSDM20NameError) Error() string { return e.msg }

// Is makes errors.Is(err, ErrQSDM20NameRule) true.
func (e *QSDM20NameError) Is(target error) bool { return target == ErrQSDM20NameRule }

func qsdm20NameRefusal(msg string) error { return &QSDM20NameError{msg: msg} }

func qsdm20IsAlnum(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// qsdm20K1 keeps the ASCII letters and digits of s, uppercased.
func qsdm20K1(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !qsdm20IsAlnum(c) {
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// qsdm20K2 keeps the ASCII letters and digits of s and maps each one on its
// own case: l, I and 1 to 1; O, o and 0 to O; S, s and 5 to S; B, b and 8 to
// B; every other letter uppercased (L stays L, i becomes I).
func qsdm20K2(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !qsdm20IsAlnum(c) {
			continue
		}
		switch c {
		case 'l', 'I', '1':
			c = '1'
		case 'O', 'o', '0':
			c = 'O'
		case 'S', 's', '5':
			c = 'S'
		case 'B', 'b', '8':
			c = 'B'
		default:
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// qsdm20NameChar reports whether c may appear in a name.
func qsdm20NameChar(c byte) bool {
	switch c {
	case ' ', '.', '-', '&', '\'':
		return true
	}
	return qsdm20IsAlnum(c)
}

// qsdm20NameWordSep reports whether c splits a name into words.
func qsdm20NameWordSep(c rune) bool {
	switch c {
	case ' ', '.', '-', '&', '\'':
		return true
	}
	return false
}

// qsdm20ReservedKey: K1 is CELL or QSDM, or K2 is CELL, CE11 or QSDM.
func qsdm20ReservedKey(s string) bool {
	switch qsdm20K1(s) {
	case "CELL", "QSDM":
		return true
	}
	switch qsdm20K2(s) {
	case "CELL", "CE11", "QSDM":
		return true
	}
	return false
}

// qsdm20SymbolReserved reports whether a symbol is reserved.
func qsdm20SymbolReserved(symbol string) bool { return qsdm20ReservedKey(symbol) }

// qsdm20NameReserved reports whether a name, or any word of it, is reserved.
func qsdm20NameReserved(name string) bool {
	if qsdm20ReservedKey(name) {
		return true
	}
	for _, w := range strings.FieldsFunc(name, qsdm20NameWordSep) {
		if qsdm20ReservedKey(w) {
			return true
		}
	}
	return false
}

// qsdm20SameLook reports whether a new text a looks the same as an existing
// text b: K1 equal or K2 equal. A text with no letter or digit looks like
// nothing.
func qsdm20SameLook(a, b string) bool {
	a1 := qsdm20K1(a)
	if a1 == "" {
		return false
	}
	return a1 == qsdm20K1(b) || qsdm20K2(a) == qsdm20K2(b)
}

// checkQSDM20NameChars applies the name's character rule.
func checkQSDM20NameChars(name string) error {
	if name == "" || len(name) > qsdm20MaxNameLen {
		// Every allowed character is one byte, so a name of allowed
		// characters has as many bytes as characters.
		for i := 0; i < len(name); i++ {
			if !qsdm20NameChar(name[i]) {
				return qsdm20NameRefusal(QSDM20NameCharsText)
			}
		}
		return qsdm20NameRefusal(QSDM20NameLengthText)
	}
	for i := 0; i < len(name); i++ {
		if !qsdm20NameChar(name[i]) {
			return qsdm20NameRefusal(QSDM20NameCharsText)
		}
	}
	if qsdm20K1(name) == "" {
		return qsdm20NameRefusal(QSDM20NameLetterText)
	}
	return nil
}

// CheckQSDM20NameRule applies the stateless half of the name rule to a new
// token's symbol and name: the name's characters, its letter or digit, and
// the reserved words. It does not apply the symbol's field rule
// (ValidateQSDM20Action does).
func CheckQSDM20NameRule(symbol, name string) error {
	if err := checkQSDM20NameChars(name); err != nil {
		return err
	}
	if qsdm20SymbolReserved(symbol) || qsdm20NameReserved(name) {
		return qsdm20NameRefusal(QSDM20ReservedText)
	}
	return nil
}

// qsdm20NamedToken is one token as the name rule sees it.
type qsdm20NamedToken struct{ id, symbol, name string }

// qsdm20TakenBy returns the refusal for a new symbol and name against one
// existing token, or nil. The symbol is compared first.
func qsdm20TakenBy(symbol, name string, tok qsdm20NamedToken) error {
	if qsdm20SameLook(symbol, tok.symbol) {
		return qsdm20NameRefusal(fmt.Sprintf("symbol looks the same as token %s's symbol %s", tok.id, tok.symbol))
	}
	if qsdm20SameLook(name, tok.name) {
		return qsdm20NameRefusal(fmt.Sprintf("name looks the same as token %s's name %s", tok.id, tok.name))
	}
	return nil
}

// qsdm20NameIndex maps each key of the tokens in one token map (K1 and K2 of
// the symbol, K1 and K2 of the name) to the token with the lowest id that has
// it, so a check costs a few map reads instead of a pass over every token.
//
// It is worked out from the store's token map and never written by the
// token applier. qsdm20NameTaken brings it up to date before every lookup:
//   - another map (RestoreFromChainReplay, the undo and replay path, puts a
//     new one in place): built again from scratch;
//   - the same map with more entries (a create applied; within one map a
//     token is only ever added, and its symbol and name never change): the
//     new tokens are added, and if a token it holds is gone it is built
//     again;
//   - the same map with as many entries: unchanged.
type qsdm20NameIndex struct {
	// from is the map the index was built from. Holding it keeps its
	// address from being reused by a later map, so comparing the addresses
	// tells whether the store still has it.
	from map[string]*qsdm20Token
	size int // len(from) when the index last caught up with it
	seen map[*qsdm20Token]struct{}

	symK1, symK2, nameK1, nameK2 map[string]*qsdm20Token
}

func newQSDM20NameIndex(from map[string]*qsdm20Token) *qsdm20NameIndex {
	x := &qsdm20NameIndex{
		from:   from,
		size:   len(from),
		seen:   make(map[*qsdm20Token]struct{}, len(from)),
		symK1:  make(map[string]*qsdm20Token, len(from)),
		symK2:  make(map[string]*qsdm20Token, len(from)),
		nameK1: make(map[string]*qsdm20Token, len(from)),
		nameK2: make(map[string]*qsdm20Token, len(from)),
	}
	for _, tok := range from {
		if tok != nil {
			x.add(tok)
		}
	}
	return x
}

// qsdm20IndexKey records tok under key unless a token with a lower id has it.
func qsdm20IndexKey(m map[string]*qsdm20Token, key string, tok *qsdm20Token) {
	if key == "" {
		return
	}
	if have, ok := m[key]; ok && have.id <= tok.id {
		return
	}
	m[key] = tok
}

func (x *qsdm20NameIndex) add(tok *qsdm20Token) {
	x.seen[tok] = struct{}{}
	qsdm20IndexKey(x.symK1, qsdm20K1(tok.symbol), tok)
	qsdm20IndexKey(x.symK2, qsdm20K2(tok.symbol), tok)
	qsdm20IndexKey(x.nameK1, qsdm20K1(tok.name), tok)
	qsdm20IndexKey(x.nameK2, qsdm20K2(tok.name), tok)
}

// catchUp brings x up to date with tokens and reports whether it could; on
// false the caller builds a new index.
func (x *qsdm20NameIndex) catchUp(tokens map[string]*qsdm20Token) bool {
	if x == nil || reflect.ValueOf(x.from).UnsafePointer() != reflect.ValueOf(tokens).UnsafePointer() {
		return false
	}
	switch n := len(tokens); {
	case n == x.size:
		return true
	case n < x.size:
		return false
	}
	known, hits := len(x.seen), 0
	var added []*qsdm20Token
	for _, tok := range tokens {
		if tok == nil {
			continue
		}
		if _, ok := x.seen[tok]; ok {
			hits++
			continue
		}
		added = append(added, tok)
	}
	if hits != known {
		return false
	}
	for _, tok := range added {
		x.add(tok)
	}
	x.size = len(tokens)
	return true
}

// lowerQSDM20Token returns the one of a and b with the lower id; nil counts
// as absent.
func lowerQSDM20Token(a, b *qsdm20Token) *qsdm20Token {
	if a == nil || (b != nil && b.id < a.id) {
		return b
	}
	return a
}

// qsdm20NameTaken checks a new symbol and name against the tokens in the
// store, through the store's name index (qsdm20NameIndex), which follows
// every apply, restore and replay. When several tokens match, the refusal
// names a symbol match before a name match, and then the lowest token id.
func (s *QSDM20StateStore) qsdm20NameTaken(symbol, name string) error {
	if s == nil {
		return nil
	}
	// The new text's keys, once. A text with no letter or digit looks like
	// nothing, and the index has no empty key.
	sk1, sk2 := qsdm20K1(symbol), qsdm20K2(symbol)
	nk1, nk2 := qsdm20K1(name), qsdm20K2(name)
	if sk1 == "" && nk1 == "" {
		return nil
	}
	hit, kind := func() (qsdm20NamedToken, int) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		s.namesMu.Lock()
		defer s.namesMu.Unlock()
		// Taken out while it is worked on: if anything here ever panicked,
		// the next lookup builds it again rather than trust a half-made one.
		x := s.names
		s.names = nil
		if !x.catchUp(s.tokens) {
			x = newQSDM20NameIndex(s.tokens)
		}
		s.names = x
		if tok := lowerQSDM20Token(x.symK1[sk1], x.symK2[sk2]); tok != nil {
			return qsdm20NamedToken{tok.id, tok.symbol, tok.name}, 1
		}
		if tok := lowerQSDM20Token(x.nameK1[nk1], x.nameK2[nk2]); tok != nil {
			return qsdm20NamedToken{tok.id, tok.symbol, tok.name}, 2
		}
		return qsdm20NamedToken{}, 0
	}()
	switch kind {
	case 1:
		return qsdm20NameRefusal(fmt.Sprintf("symbol looks the same as token %s's symbol %s", hit.id, hit.symbol))
	case 2:
		return qsdm20NameRefusal(fmt.Sprintf("name looks the same as token %s's name %s", hit.id, hit.name))
	}
	return nil
}

// qsdm20CreateOf decodes tx's create action. ok is false for anything else:
// another contract, another action or a payload that does not decode (the
// token rules refuse that one on their own).
func qsdm20CreateOf(tx *mempool.Tx) (a QSDM20Action, ok bool) {
	if tx == nil || tx.ContractID != QSDM20ContractID {
		return QSDM20Action{}, false
	}
	a, err := DecodeQSDM20Payload(tx.Payload)
	if err != nil || a.Action != QSDM20ActionCreate {
		return QSDM20Action{}, false
	}
	return a, true
}

// QSDM20NameAdmissionChecker is the mempool admission layer of the name
// rule. It runs next first. Then, for a QSDM-20 create judged at the next
// block (nextHeight) from the activation height, it refuses one that breaks
// the rule or whose symbol or name looks the same as a token in tokens() (a
// *QSDM20NameError). A create already waiting in the pool is the pool's own
// check (QSDM20NameConflictKeys). Below the activation height it adds
// nothing. tokens may be nil or return nil: then no state is checked.
func QSDM20NameAdmissionChecker(nextHeight func() (uint64, bool), tokens func() *QSDM20StateStore, next func(*mempool.Tx) error) func(*mempool.Tx) error {
	return func(tx *mempool.Tx) error {
		if next != nil {
			if err := next(tx); err != nil {
				return err
			}
		}
		return qsdm20NameAdmit(tx, nextHeight, tokens)
	}
}

func qsdm20NameAdmit(tx *mempool.Tx, nextHeight func() (uint64, bool), tokens func() *QSDM20StateStore) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = qsdm20NameRefusal(qsdm20NameUncheckedTxt)
		}
	}()
	if tx == nil || tx.ContractID != QSDM20ContractID {
		return nil
	}
	active, _, herr := qsdm20RulesAt(nextHeight)
	if herr != nil || !active {
		// QSDM20AdmissionChecker refuses the transaction on its own.
		return nil
	}
	a, ok := qsdm20CreateOf(tx)
	if !ok {
		return nil
	}
	if err := CheckQSDM20NameRule(a.Symbol, a.Name); err != nil {
		return err
	}
	if tokens != nil {
		return tokens().qsdm20NameTaken(a.Symbol, a.Name)
	}
	return nil
}

// qsdm20NameKeys are the pool's conflict keys of a create: K1 and K2 of the
// symbol and of the name, each in its own namespace.
func qsdm20NameKeys(symbol, name string) []string {
	keys := make([]string, 0, 4)
	for _, k := range [...]struct{ tag, v string }{
		{"qsdm20/symbol/k1:", qsdm20K1(symbol)}, {"qsdm20/symbol/k2:", qsdm20K2(symbol)},
		{"qsdm20/name/k1:", qsdm20K1(name)}, {"qsdm20/name/k2:", qsdm20K2(name)},
	} {
		if k.v != "" {
			keys = append(keys, k.tag+k.v)
		}
	}
	return keys
}

// QSDM20NameConflictKeys returns the function mempool.SetConflictKeys takes:
// a QSDM-20 create judged at the next block from the activation height has
// the K1 and K2 of its symbol and of its name as keys, so the pool refuses a
// second create while one that looks the same is waiting
// (mempool.ErrConflictPending; the submit route answers
// QSDM20NameWaitingText). Everything else has no keys.
func QSDM20NameConflictKeys(nextHeight func() (uint64, bool)) func(*mempool.Tx) []string {
	return func(tx *mempool.Tx) (keys []string) {
		defer func() {
			if recover() != nil {
				keys = nil
			}
		}()
		if tx == nil || tx.ContractID != QSDM20ContractID {
			return nil
		}
		if active, _, err := qsdm20RulesAt(nextHeight); err != nil || !active {
			return nil
		}
		a, ok := qsdm20CreateOf(tx)
		if !ok {
			return nil
		}
		return qsdm20NameKeys(a.Symbol, a.Name)
	}
}

// qsdm20StoreHolder is an applier that holds the token state
// (*EnrollmentAwareApplier).
type qsdm20StoreHolder interface {
	QSDM20StateStore() *QSDM20StateStore
}

// qsdm20NameScope applies the name rule to the creates of one block that
// ProduceBlockLead builds, from the QSDM-20 activation height: a create that
// breaks the rule, or whose symbol or name looks the same as a token in the
// state or as a create applied earlier in the block, is left out with a
// TxFailed receipt and a log line, and leaves the pool with the block. It is
// producer policy: followers do not check it.
type qsdm20NameScope struct {
	active bool
	height uint64
	tokens *QSDM20StateStore
	block  []qsdm20NamedToken // creates applied earlier in this block
}

// newQSDM20NameScopeLocked returns the scope of the block at height. It is
// inert for ProduceBlock (led false), below the activation height, and on a
// producer whose BlockProducer.qsdm20NamePolicyOff is set (tests only).
// The caller holds bp.mu.
func (bp *BlockProducer) newQSDM20NameScopeLocked(height uint64, led bool) *qsdm20NameScope {
	s := &qsdm20NameScope{height: height}
	if !led || bp.qsdm20NamePolicyOff || !QSDM20ActiveAt(height) {
		return s
	}
	s.active = true
	if h, ok := bp.applier.(qsdm20StoreHolder); ok && h != nil {
		s.tokens = h.QSDM20StateStore()
	}
	if s.tokens == nil {
		// The rule then sees only the creates of this block. Production's
		// applier holds the token state; say so if one ever does not.
		log.Printf("chain: block %d: the QSDM-20 name rule has no token state to check (applier %T); only creates in this block are compared", height, bp.applier)
	}
	return s
}

// check reports whether tx may join the block. It changes nothing.
func (s *qsdm20NameScope) check(tx *mempool.Tx) (err error) {
	if s == nil || !s.active {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			err = qsdm20NameRefusal(qsdm20NameUncheckedTxt)
		}
		if err != nil {
			id := ""
			if tx != nil {
				id = tx.ID
			}
			log.Printf("chain: block %d: left out QSDM-20 create %s: %v", s.height, id, err)
		}
	}()
	a, ok := qsdm20CreateOf(tx)
	if !ok {
		return nil
	}
	if err := CheckQSDM20NameRule(a.Symbol, a.Name); err != nil {
		return err
	}
	if err := s.tokens.qsdm20NameTaken(a.Symbol, a.Name); err != nil {
		return err
	}
	for _, tok := range s.block {
		if err := qsdm20TakenBy(a.Symbol, a.Name, tok); err != nil {
			return err
		}
	}
	return nil
}

// include records a create that applied in this block.
func (s *qsdm20NameScope) include(tx *mempool.Tx) {
	if s == nil || !s.active {
		return
	}
	defer func() { _ = recover() }()
	a, ok := qsdm20CreateOf(tx)
	if !ok {
		return
	}
	s.block = append(s.block, qsdm20NamedToken{id: QSDM20TokenID(tx.Sender, tx.Nonce), symbol: a.Symbol, name: a.Name})
}
