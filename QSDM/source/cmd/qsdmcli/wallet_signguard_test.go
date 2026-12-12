package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/edgepool"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/attest/hmac"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/pulseclient"
	"github.com/blackbeardONE/QSDM/pkg/wallet"
	"github.com/blackbeardONE/QSDM/pkg/walletrecovery"
)

var (
	guardAddr  = strings.Repeat("ab", 32)
	guardOther = strings.Repeat("cd", 32)
	guardToken = strings.Repeat("ef", 32)

	// What the QSDM Account server asks a wallet to sign (pkg/account).
	guardSignIn = "QSDM Account wallet sign-in\nVersion: 1\nPurpose: Open or create a QSDM Account profile\n" +
		"Origin: https://qsdm.tech\nAddress: " + guardAddr + "\nChallenge: c1\nExpires: 2026-12-18T19:00:00Z\n" +
		"This signature does not authorize a transfer or restore previous account identities."
	// Hive's referral registration (qsdmReferrals.ts), signed through wallet sign.
	guardReferral = `{"id":"hive_ref_1765000000000_0123456789abcdef","referrer":"` + guardOther + `","referred":"` +
		guardAddr + `","referral_code":"ABCDEF","timestamp":"2026-12-18T19:00:00.000Z","signature":""}`
	// A release manifest as new_hive_release_manifest.ps1 writes it.
	guardManifest = "{\r\n    \"schema\":  \"qsdm.hive-release.v2\",\r\n    \"platform\":  \"windows\",\r\n" +
		"    \"version\":  \"1.4.30\"\r\n}\r\n"
	// Texts that wallet sign keeps signing in its default mode: the byte 0xFF
	// followed by text, and text that starts with qsdm20-, in either case.
	guardFFText      = append([]byte{0xFF}, "plain text\nsecond line"...)
	guardQsdm20Text  = "qsdm20-example v1|x"
	guardQsdm20Upper = "QSDM20-EXAMPLE V1|X"
)

// mustBytes returns a helper that fails t when a signing-bytes producer fails:
// mustBytes(t)(producer(...)).
func mustBytes(t *testing.T) func([]byte, error) []byte {
	return func(b []byte, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
}

func guardTokenDigest() []byte {
	return chain.QSDM20SigningDigest(guardAddr, 7, 100, chain.QSDM20Action{
		Action: chain.QSDM20ActionTransfer, Token: guardToken, To: guardOther, Amount: "1000"})
}

func guardTransferBytes(t *testing.T) []byte {
	t.Helper()
	return mustBytes(t)(wallet.TransactionData{ID: "t1", Sender: guardAddr, Recipient: guardOther,
		Amount: 1.5, Fee: 0.01, GeoTag: "US", ParentCells: []string{"p1", "p2"}, Nonce: 7,
		Timestamp: "2026-12-18T19:00:00Z"}.CanonicalBytes())
}

func guardTaskBytes(t *testing.T) []byte {
	t.Helper()
	return mustBytes(t)(chain.CanonicalTaskActionSigningBytes(chain.TaskAction{ID: "a1", Sender: guardAddr,
		TaskID: "task-1", Action: "fund", Amount: 5, Nonce: 3, Timestamp: "2026-12-18T19:00:00Z"}))
}

// guardKeystore is a keystore with passphrase "test" in a file, and its public key.
func guardKeystore(t *testing.T) (keystorePath, passphrasePath, publicKeyHex string) {
	t.Helper()
	keystorePath, _, publicKeyHex = makeKeystoreFile(t)
	passphrasePath = filepath.Join(t.TempDir(), "pass.txt")
	if err := os.WriteFile(passphrasePath, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	return keystorePath, passphrasePath, publicKeyHex
}

// lengthPrefixed joins fields as a bridge event's signing bytes do: each one
// as a 4-byte big-endian length and its bytes.
func lengthPrefixed(fields ...string) []byte {
	var out []byte
	for _, field := range fields {
		out = binary.BigEndian.AppendUint32(out, uint32(len(field)))
		out = append(out, field...)
	}
	return out
}

func TestChainSigningFormFindsEveryWalletSigningForm(t *testing.T) {
	operator, err := hmac.Bundle{ChallengeBind: "bind", ChallengeSig: "sig", ChallengeSignerID: "signer-1",
		ComputeCap: "8.6", CUDAVersion: "12.4", DriverVer: "550.54", GPUName: "NVIDIA GeForce RTX 3050",
		GPUUUID: "GPU-1", IssuedAt: 1765000000, NodeID: "node-1", Nonce: "00"}.
		CanonicalForOperatorSignature(mining.Proof{Version: 2, Epoch: 3, Height: 1400000, MinerAddr: guardAddr,
			BatchCount: 1, Attestation: mining.Attestation{Type: "nvidia-hmac-v1", GPUArch: "ampere", IssuedAt: 1765000000}})
	if err != nil {
		t.Fatal(err)
	}
	walletForms := []struct {
		name, use string
		msg       []byte
	}{
		{"QSDM-20 token transfer digest", "sign-token-tx", guardTokenDigest()},
		{"SignedTx v2 digest", "sign-token-tx", chain.TxSigningHashV2(&mempool.Tx{ID: "tx-1", Sender: guardAddr,
			Recipient: guardOther, Amount: 2.5, Fee: 0.001, Nonce: 9})},
		{"CELL transfer", "sign-tx", guardTransferBytes(t)},
		{"task action", "sign-task-action", guardTaskBytes(t)},
		{"CELL stream action", "sign-stream-action", mustBytes(t)(chain.StreamActionSigningBytes(chain.StreamAction{
			ID: "s1", Sender: guardAddr, StreamID: "stream-1", Action: "open", Provider: guardOther,
			SessionPublicKey: guardToken, PriceDust: 200000000, PricePeriodSeconds: 2592000, BudgetDust: 100000000,
			Nonce: 4, Timestamp: "2026-12-18T19:00:00Z"}))},
		{"wallet recovery registration", "enable-recovery", mustBytes(t)(chain.RecoveryCapsuleActionSigningBytes(
			chain.RecoveryCapsuleAction{ID: "legacy-recovery-1", Sender: guardAddr, Action: chain.RecoveryCapsuleActionRegister,
				Locator: "loc-1", Capsule: walletrecovery.LegacyCapsule{Version: 1, Scheme: "legacy", Locator: "loc-1",
					Address: guardAddr, Cipher: "aes-256-gcm", Nonce: "00", Ciphertext: "11", CreatedAt: "2026-12-18T19:00:00Z"},
				Nonce: 2, Timestamp: "2026-12-18T19:00:00Z"}))},
		{"mining enrollment", "enroll", mustBytes(t)(enrollment.SignedEnvelope{ID: "e1", Sender: guardAddr, Nonce: 1,
			Fee: 0.001, ContractID: "qsdm/enroll/v2",
			PayloadB64: base64.StdEncoding.EncodeToString([]byte(`{"node_id":"node-1"}`))}.CanonicalBytes())},
		{"PULSE transaction", "sign-pulse", pulseclient.TxSigningBytes(guardAddr, 5, 0,
			[]byte(`{"op":"join","pool":"`+guardOther+`"}`))},
		{"PULSE login", "sign-pulse", append([]byte(pulseclient.RegisterDomain), guardAddr...)},
		{"mining operator signature", "miner", operator},
	}
	for _, row := range walletForms {
		form, found := chainSigningForm(row.msg)
		if !found || !strings.Contains(form.use, row.use) {
			t.Errorf("%s: chainSigningForm = %+v, %v; want a form whose use names %q", row.name, form, found, row.use)
		}
		// The website rules (rules qsdm-text-v1) refuse every one of them too.
		if problem := textMessageProblem(row.msg); problem == "" {
			t.Errorf("%s: the text rules would let it be signed", row.name)
		}
	}

	settlement := edgepool.PoolProof{ProofID: "ABCDEF", CoordinatorID: "relay-1", WindowStart: "2026-12-18T19:00:00Z",
		WindowEnd: "2026-12-18T20:00:00Z", WorkerCount: 1, JobCount: 2, TotalUnits: 3, ReceiptRoot: "00"}
	nodeForms := []struct {
		name string
		msg  []byte
	}{
		{"mining challenge", append([]byte("qsdm.v2.challenge\x00\x06node-1"), make([]byte, 33)...)},
		{"bridge event", lengthPrefixed("QSDM-BRIDGE-EVENT-v1", "lock", "node-1", "2026-12-18T19:00:00Z", guardAddr, "{}")},
		{"Edge settlement v1", mustBytes(t)(edgepool.SettlementProofCanonicalBytes(settlement))},
		{"Edge settlement v2", mustBytes(t)(edgepool.SettlementProofCanonicalBytesV2(settlement))},
	}
	for _, row := range nodeForms {
		if form, found := chainSigningForm(row.msg); !found || !strings.Contains(form.use, "never a wallet") {
			t.Errorf("%s: chainSigningForm = %+v, %v", row.name, form, found)
		}
		if problem := textMessageProblem(row.msg); problem == "" {
			t.Errorf("%s: the text rules would let it be signed", row.name)
		}
	}

	transfer := guardTransferBytes(t)
	task := guardTaskBytes(t)
	signedTask := bytes.Replace(task, []byte(`"signature":""`), []byte(`"signature":"00"`), 1)
	if bytes.Equal(signedTask, task) {
		t.Fatalf("task signing bytes have no empty signature: %s", task)
	}
	notFound := []struct {
		name string
		msg  []byte
	}{
		{"CELL transfer with a space after {", append([]byte("{ "), transfer[1:]...)},
		{"task action with a signature", signedTask},
		{"Hive referral registration", []byte(guardReferral)},
		{"pretty release manifest with CRLF", []byte(guardManifest)},
		{"0xFF followed by text", guardFFText},
		{"qsdm20- text", []byte(guardQsdm20Text)},
		{"qsdm20- text in upper case", []byte(guardQsdm20Upper)},
		{"QSDM Account sign-in", []byte(guardSignIn)},
		{"game link code", []byte("QSDM-LINK:0123456789abcdef:0123456789abcdef0123456789abcdef:example-game:1765000000")},
		{"31 bytes", bytes.Repeat([]byte("x"), 31)},
		{"33 bytes", bytes.Repeat([]byte("x"), 33)},
		{"WEB_WALLET.md example", []byte(`{"sender":"0xabc","amount":100}`)},
	}
	for _, row := range notFound {
		if form, found := chainSigningForm(row.msg); found {
			t.Errorf("%s: taken for %q", row.name, form.what)
		}
	}
}

func TestWalletSignDefaultModeRefusesSigningForms(t *testing.T) {
	c := &CLI{}
	missing := filepath.Join(t.TempDir(), "missing-wallet.json")
	for _, tc := range []struct {
		name, want string
		msg        []byte
	}{
		{"token transfer digest", "sign-token-tx", guardTokenDigest()},
		{"CELL transfer", "sign-tx", guardTransferBytes(t)},
	} {
		for _, viaStdin := range []bool{false, true} {
			args := []string{"--in", missing, "--passphrase-file", missing, "--message", hex.EncodeToString(tc.msg)}
			stdin := ""
			if viaStdin {
				args = []string{"--in", missing, "--passphrase-file", missing, "--message-file", "-"}
				stdin = string(tc.msg)
			}
			stdout, _, err := runCLIWithIO(t, stdin, func() error { return c.walletSign(args) })
			// Refused before the keystore is read: the error is not about the missing file.
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "missing-wallet") {
				t.Fatalf("%s (stdin %v): error = %v, want a refusal that names %s", tc.name, viaStdin, err, tc.want)
			}
			if stdout != "" {
				t.Fatalf("%s (stdin %v): stdout = %q", tc.name, viaStdin, stdout)
			}
		}
	}

	keystorePath, passphrasePath, publicKeyHex := guardKeystore(t)
	for _, tc := range []struct {
		name     string
		msg      []byte
		viaStdin bool
	}{
		{"release manifest", []byte(guardManifest), true},
		{"0xFF followed by text", guardFFText, false},
		{"qsdm20- text", []byte(guardQsdm20Text), false},
		{"Hive referral registration", []byte(guardReferral), true},
	} {
		args := []string{"--in", keystorePath, "--passphrase-file", passphrasePath, "--message", hex.EncodeToString(tc.msg)}
		stdin := ""
		if tc.viaStdin {
			args = []string{"--in", keystorePath, "--passphrase-file", passphrasePath, "--message-file", "-"}
			stdin = string(tc.msg)
		}
		stdout, _, err := runCLIWithIO(t, stdin, func() error { return c.walletSign(args) })
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		// A plain ML-DSA-87 signature over the exact bytes, as before.
		if err := verifyMLDSA87Signature(publicKeyHex, stdout, tc.msg); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

func TestWalletSignRawDigest(t *testing.T) {
	keystorePath, passphrasePath, publicKeyHex := guardKeystore(t)
	missing := filepath.Join(t.TempDir(), "missing-wallet.json")
	c := &CLI{}
	sign := func(keystore, passphrase string, extra ...string) (string, string, error) {
		args := append([]string{"--in", keystore, "--passphrase-file", passphrase}, extra...)
		return runCLIWithIO(t, "", func() error { return c.walletSign(args) })
	}

	digest := guardTokenDigest()
	stdout, stderr, err := sign(keystorePath, passphrasePath, "--raw-digest", "--message", hex.EncodeToString(digest))
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyMLDSA87Signature(publicKeyHex, stdout, digest); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "warning") || !strings.Contains(stderr, hex.EncodeToString(digest)) {
		t.Fatalf("stderr = %q, want a warning that shows the digest", stderr)
	}

	// Refused before the keystore is opened or a passphrase is read: the error is
	// not about the missing files.
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"31 bytes with --raw-digest", "exactly 32 bytes",
			[]string{"--raw-digest", "--message", hex.EncodeToString(bytes.Repeat([]byte{7}, 31))}},
		{"33 bytes with --raw-digest", "exactly 32 bytes",
			[]string{"--raw-digest", "--message", hex.EncodeToString(bytes.Repeat([]byte{7}, 33))}},
		{"--raw-digest --text", "cannot be combined",
			[]string{"--raw-digest", "--text", "--message", hex.EncodeToString(digest)}},
	} {
		stdout, _, err := sign(missing, missing, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "missing-wallet") ||
			stdout != "" {
			t.Fatalf("%s: error = %v (stdout %q), want a refusal that says %q", tc.name, err, stdout, tc.want)
		}
	}
}

type textMessageVector struct {
	Name   string  `json:"name"`
	Text   *string `json:"text"`
	Hex    string  `json:"hex"`
	Expect string  `json:"expect"`
	Only   string  `json:"only"`
}

func readTextMessageVectors(t *testing.T) []textMessageVector {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "text-message-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []textMessageVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return file.Vectors
}

func TestTextMessageVectors(t *testing.T) {
	checked := 0
	for _, vector := range readTextMessageVectors(t) {
		if vector.Only == "ts" {
			continue
		}
		var msg []byte
		var err error
		switch {
		case vector.Text != nil && vector.Hex == "":
			msg = []byte(*vector.Text)
		case vector.Text == nil && vector.Hex != "":
			if msg, err = hex.DecodeString(vector.Hex); err != nil {
				t.Fatalf("%s: %v", vector.Name, err)
			}
		default:
			t.Fatalf("%s: a vector has text or hex, not both", vector.Name)
		}
		want := vector.Expect
		if want == "ok" {
			want = ""
		}
		if got := textMessageProblem(msg); got != want {
			t.Errorf("%s: textMessageProblem = %q, want %q", vector.Name, got, want)
		}
		if (len(msg) == 32) != (vector.Expect == textDigestLength) {
			t.Errorf("%s: only the digest-length vectors may be exactly 32 bytes (this one is %d)", vector.Name, len(msg))
		}
		checked++
	}
	if checked < 40 {
		t.Fatalf("checked %d vectors, want the whole file", checked)
	}
}

// Each invisibleRanges entry has a vector at its first and at its last code
// point, and that code point is the vector's only character outside printable
// ASCII. A range added here needs its vectors; a range narrowed or dropped in
// either copy of the rules then fails TestTextMessageVectors or Hive's
// qsdmTextMessagePolicy.spec.ts.
func TestTextMessageVectorsCoverEveryInvisibleRange(t *testing.T) {
	alone := map[rune]bool{}
	for _, vector := range readTextMessageVectors(t) {
		if vector.Expect != textInvisibleCharacter || vector.Text == nil || vector.Only == "ts" {
			continue
		}
		var outside []rune
		for _, r := range *vector.Text {
			if r < 0x20 || r > 0x7E {
				outside = append(outside, r)
			}
		}
		if len(outside) == 1 {
			alone[outside[0]] = true
		}
	}
	for _, span := range invisibleRanges {
		for _, r := range []rune{span[0], span[1]} {
			if !alone[r] {
				t.Errorf("no invisible-character vector for U+%04X alone (range U+%04X-U+%04X)", r, span[0], span[1])
			}
		}
	}
}

func TestWalletSignTextMode(t *testing.T) {
	keystorePath, passphrasePath, publicKeyHex := guardKeystore(t)
	missing := filepath.Join(t.TempDir(), "missing-wallet.json")
	c := &CLI{}
	sign := func(keystore, passphrase string, msg []byte) (string, error) {
		stdout, _, err := runCLIWithIO(t, string(msg), func() error {
			return c.walletSign([]string{"--in", keystore, "--passphrase-file", passphrase, "--text", "--message-file", "-"})
		})
		return stdout, err
	}
	for _, tc := range []struct {
		name, reason string
		msg          []byte
	}{
		{"32 ASCII bytes", textDigestLength, []byte("abcdefghijklmnopqrstuvwxyz012345")},
		{"canonical CELL transfer", textJSON, guardTransferBytes(t)},
		{"PULSE transaction tag", textControlCharacter,
			[]byte("QSDM/pulse/tx/v1\x00{\"sender\":\"x\",\"nonce\":1,\"fee\":\"0\",\"payload\":\"{}\"}")},
		{"0xFF followed by text", textNotUTF8, guardFFText},
	} {
		// Refused before the keystore is opened or a passphrase is read: the
		// error is not about the missing files.
		stdout, err := sign(missing, missing, tc.msg)
		if err == nil || !strings.Contains(err.Error(), "("+tc.reason+")") || strings.Contains(err.Error(), "missing-wallet") ||
			stdout != "" {
			t.Fatalf("%s: error = %v (stdout %q), want a refusal with reason %s", tc.name, err, stdout, tc.reason)
		}
	}
	for _, msg := range []string{guardSignIn, "ownership challenge"} {
		stdout, err := sign(keystorePath, passphrasePath, []byte(msg))
		if err != nil {
			t.Fatalf("%q: %v", msg, err)
		}
		if err := verifyMLDSA87Signature(publicKeyHex, stdout, []byte(msg)); err != nil {
			t.Fatalf("%q: %v", msg, err)
		}
	}
}
