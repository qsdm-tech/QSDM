package main

// What `qsdmcli wallet sign` checks before it signs raw bytes: it refuses the
// exact signing bytes of a QSDM transaction or action and names the command
// that signs it (chainSigningForm). With --text it signs only plain text under
// the rules QSDM Hive applies to messages from websites and links
// (textMessageProblem, rules qsdm-text-v1).

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/wallet"
)

// The reasons textMessageProblem gives. QSDM Hive gives the same ones in the
// same order (apps/qsdm-hive/qsdm-hive-main/src/main/services/
// qsdmTextMessagePolicy.ts), and testdata/text-message-vectors.json keeps the
// two in step: change the vectors first.
const (
	textEmpty                = "empty"
	textNotUTF8              = "not-utf8"
	textDigestLength         = "digest-length"
	textReplacementCharacter = "replacement-character"
	textControlCharacter     = "control-character"
	textInvisibleCharacter   = "invisible-character"
	textJSON                 = "json"
	textReservedPrefix       = "reserved-prefix"
)

// invisibleRanges are code points that show as nothing, or change how the
// text around them is shown. U+FE0E and U+FE0F (text and emoji presentation)
// stay allowed, so emoji work. Noncharacters are checked in isInvisible.
var invisibleRanges = [][2]rune{
	{0x00AD, 0x00AD}, {0x034F, 0x034F}, {0x061C, 0x061C}, {0x115F, 0x1160},
	{0x17B4, 0x17B5}, {0x180B, 0x180F}, {0x200B, 0x200F}, {0x2028, 0x202E},
	{0x2060, 0x206F}, {0x3164, 0x3164}, {0xFE00, 0xFE0D}, {0xFEFF, 0xFEFF},
	{0xFFA0, 0xFFA0}, {0xFFF0, 0xFFFC}, {0x1BCA0, 0x1BCA3}, {0x1D173, 0x1D17A},
	{0xE0000, 0xE0FFF},
}

func isInvisible(r rune) bool {
	for _, span := range invisibleRanges {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	// Noncharacters: U+FDD0-U+FDEF and every code point ending in FFFE or FFFF.
	return (r >= 0xFDD0 && r <= 0xFDEF) || r&0xFFFE == 0xFFFE
}

// reservedTextPrefixes begin QSDM protocol tags; qsdm20- is a reserved QSDM
// prefix. They are matched without regard to ASCII case.
var reservedTextPrefixes = []string{"qsdm20-", "qsdm/", "qsdm.", "qsdm:"}

// hasASCIIFoldPrefix reports whether b starts with prefix (lowercase ASCII),
// mapping only A-Z to a-z. bytes.EqualFold is not used: it also folds
// characters such as U+017F (long s) to ASCII letters.
func hasASCIIFoldPrefix(b []byte, prefix string) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

// textMessageProblem applies rules qsdm-text-v1 to the exact bytes to be
// signed. It returns the first rule they break, or "" when they are plain
// text that cannot be a QSDM signing form: not exactly 32 bytes, not JSON, no
// control or invisible characters and no reserved QSDM prefix.
func textMessageProblem(msg []byte) string {
	head := bytes.TrimLeft(msg, " \t\r\n")
	if len(head) == 0 {
		return textEmpty
	}
	if !utf8.Valid(msg) {
		return textNotUTF8
	}
	if len(msg) == 32 {
		return textDigestLength
	}
	for i := 0; i < len(msg); {
		r, size := utf8.DecodeRune(msg[i:])
		switch {
		case r == utf8.RuneError:
			// msg is valid UTF-8, so this is a literal U+FFFD.
			return textReplacementCharacter
		case r == '\r':
			if i+1 >= len(msg) || msg[i+1] != '\n' {
				return textControlCharacter
			}
		case (r < 0x20 && r != '\t' && r != '\n') || (r >= 0x7F && r <= 0x9F):
			return textControlCharacter
		case isInvisible(r):
			return textInvisibleCharacter
		}
		i += size
	}
	if head[0] == '{' || head[0] == '[' {
		return textJSON
	}
	for _, prefix := range reservedTextPrefixes {
		if hasASCIIFoldPrefix(head, prefix) {
			return textReservedPrefix
		}
	}
	return ""
}

// signingForm names a QSDM signing form and what signs it.
type signingForm struct {
	what, use string
}

// signingTagForms are signing forms recognized by their first bytes.
var signingTagForms = []struct {
	prefix string
	form   signingForm
}{
	{"QSDM/pulse/", signingForm{"a PULSE pool transaction or login", "qsdmcli wallet sign-pulse-action or sign-pulse-register"}},
	{`{"domain":"qsdm:mining:`, signingForm{"a mining operator signature", "the miner, which signs these itself"}},
	{"qsdm.v2.challenge\x00", signingForm{"a mining challenge", "a node key, never a wallet"}},
	{"\x00\x00\x00\x14QSDM-BRIDGE-EVENT-v1", signingForm{"a bridge event", "a relay key, never a wallet"}},
	{`{"domain":"qsdm-edge-settlement/`, signingForm{"an Edge settlement", "a relay key, never a wallet"}},
}

// roundTrips reports whether msg is exactly canonical(v) for the v that msg
// decodes to. Each family below signs the json.Marshal output of its own type,
// which decodes and encodes back to itself byte for byte; anything else (pretty
// JSON, an extra space, other keys, a non-empty signature) does not.
func roundTrips[T any](msg []byte, canonical func(T) ([]byte, error)) bool {
	var v T
	if json.Unmarshal(msg, &v) != nil {
		return false
	}
	out, err := canonical(v)
	return err == nil && bytes.Equal(out, msg)
}

// signingJSONForms are the wallet-signed families whose signing bytes are
// compact JSON, checked with the chain's own canonical functions.
var signingJSONForms = []struct {
	form    signingForm
	matches func(msg []byte) bool
}{
	{signingForm{"a CELL transfer", "qsdmcli wallet sign-tx"},
		func(msg []byte) bool { return roundTrips(msg, wallet.TransactionData.CanonicalBytes) }},
	{signingForm{"a task action", "qsdmcli wallet sign-task-action"},
		func(msg []byte) bool { return roundTrips(msg, chain.CanonicalTaskActionSigningBytes) }},
	{signingForm{"a CELL stream action", "qsdmcli wallet sign-stream-action"},
		func(msg []byte) bool { return roundTrips(msg, chain.StreamActionSigningBytes) }},
	{signingForm{"a wallet recovery registration", "qsdmcli wallet enable-recovery"},
		func(msg []byte) bool { return roundTrips(msg, chain.RecoveryCapsuleActionSigningBytes) }},
	{signingForm{"a mining enrollment", "qsdmcli enroll or qsdmcli unenroll"},
		func(msg []byte) bool { return roundTrips(msg, enrollment.SignedEnvelope.CanonicalBytes) }},
}

// chainSigningForm reports whether msg is the exact signing form of a QSDM
// transaction or action, and which command signs it. The first match wins:
// 32 bytes, a tagged form, then the JSON families.
//
// A new wallet-signed family must add a row here and to
// TestChainSigningFormFindsEveryWalletSigningForm.
func chainSigningForm(msg []byte) (signingForm, bool) {
	if len(msg) == 32 {
		return signingForm{
			what: "32 bytes long",
			use:  "qsdmcli wallet sign-token-tx, or --raw-digest for a digest you computed yourself",
		}, true
	}
	for _, tagged := range signingTagForms {
		if bytes.HasPrefix(msg, []byte(tagged.prefix)) {
			return tagged.form, true
		}
	}
	if len(msg) == 0 || msg[0] != '{' {
		return signingForm{}, false
	}
	for _, family := range signingJSONForms {
		if family.matches(msg) {
			return family.form, true
		}
	}
	return signingForm{}, false
}
