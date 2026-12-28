package api

import (
	"math/big"
	"strings"
	"testing"
)

// The balance in a holders cursor has at most the 78 digits of 2^256 - 1, the
// largest balance there is: a longer one is refused before it is parsed.
func TestQSDM20HoldersCursorBalanceLength(t *testing.T) {
	address := strings.Repeat("a", 64)
	largest := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)).String()
	if len(largest) != qsdm20MaxBalanceDigits {
		t.Fatalf("2^256 - 1 has %d digits, qsdm20MaxBalanceDigits is %d", len(largest), qsdm20MaxBalanceDigits)
	}
	for _, balance := range []string{"0", "1", largest} {
		got, who, ok := parseQSDM20HoldersCursor(balance + ":" + address)
		if !ok || got.String() != balance || who != address {
			t.Fatalf("cursor with balance %s: got %v, %q, %v", balance, got, who, ok)
		}
	}
	for _, digits := range []int{qsdm20MaxBalanceDigits + 1, 100_000} {
		if _, _, ok := parseQSDM20HoldersCursor(strings.Repeat("9", digits) + ":" + address); ok {
			t.Fatalf("a balance of %d digits was accepted", digits)
		}
	}
}
