package main

// A local mini-chain with the HL2 producer stack and main()'s PoE wiring,
// over real HTTP: the HL1 persistence hook on a real state directory, the
// durable tip it publishes, GET /api/v1/chain/parents through
// poeParentsProbe, and POST /api/v1/wallet/submit-signed through the
// producer's WalletTransferSubmitter and accountProbeFromStore. PoE activates
// at height 4:
//
//   - a transfer naming the parents the endpoint served is accepted (202) and
//     sealed in the first enforced block, with a success receipt;
//   - a transfer without parents is refused with 422 (and never queued);
//   - a parent-less transfer that reaches the mempool by another path is
//     dropped by the producer with a failed receipt naming the PoE rule;
//   - the endpoint never serves an ID above the durable tip.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/api"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/poe"
	"github.com/blackbeardONE/QSDM/pkg/wallet"
)

// hl2poeStorage is a no-op api.StorageInterface: the block-commit path of
// submit-signed never writes to it.
type hl2poeStorage struct{}

func (hl2poeStorage) StoreTransaction([]byte) error      { return errors.New("not used") }
func (hl2poeStorage) Close() error                       { return nil }
func (hl2poeStorage) GetBalance(string) (float64, error) { return 0, errors.New("not used") }
func (hl2poeStorage) Ready() error                       { return nil }
func (hl2poeStorage) GetNonce(string) (uint64, error)    { return 0, errors.New("not used") }
func (hl2poeStorage) GetTransaction(string) (map[string]interface{}, error) {
	return nil, errors.New("not found")
}
func (hl2poeStorage) ApplyTransferAtomic(context.Context, string, string, float64, float64, uint64, string, []byte) error {
	return errors.New("not used")
}

func hl2poeEnvelope(t *testing.T, ws *wallet.WalletService, id string, nonce uint64, parents []string) []byte {
	t.Helper()
	env := wallet.TransactionData{
		ID: id, Sender: ws.GetAddress(),
		Recipient: "abababababababababababababababababababababababababababababababab",
		Amount:    1, Fee: 0.01, ParentCells: parents, Nonce: nonce,
		PublicKey: hex.EncodeToString(ws.GetPublicKey()),
		Timestamp: time.Unix(1_790_000_000, 0).UTC().Format(time.RFC3339),
	}
	canonical, err := env.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := ws.SignData(canonical)
	if err != nil {
		t.Fatal(err)
	}
	env.Signature = hex.EncodeToString(sig)
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestHL2PoEMiniChainOverHTTP(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory test")
	}
	const act = 4
	hl2poeWithActivation(t, act)
	alice, mallory, node := hl2poeWallet(t), hl2poeWallet(t), hl2poeWallet(t)

	c := hl1rStartCore(t, t.TempDir(), nil, hl1rSigner(t))
	c.plan = func(h uint64, sender string, nonce uint64) []*mempool.Tx {
		if sender != hl1rSenders[0] || h != 1 {
			return nil
		}
		return []*mempool.Tx{
			{ID: "hl2poe-fund-alice-0001", Sender: sender, Recipient: alice.GetAddress(), Amount: 100, Nonce: nonce},
			{ID: "hl2poe-fund-mallory-01", Sender: sender, Recipient: mallory.GetAddress(), Amount: 100, Nonce: nonce + 1},
		}
	}
	durable := &hl1DurableTip{}
	prior := c.st.producer.OnSealedBlock
	c.st.producer.OnSealedBlock = func(b *chain.Block) {
		if prior != nil {
			prior(b)
		}
		durable.Store(b.Height) // the HL1 hook publishes W after H1-H6
	}
	for h := uint64(0); h < act; h++ { // heights 0..3: below activation
		c.seal()
	}

	// main()'s wiring (cmd/qsdm/main.go: SetWalletTransferMempool,
	// SetMiningAccountProbe, SetLocalWalletTransferLedger(nil),
	// SetPoEParentSource).
	api.SetWalletTransferMempool(c.st.producer.WalletTransferSubmitter())
	api.SetMiningAccountProbe(accountProbeFromStore(c.st.accounts))
	api.SetLocalWalletTransferLedger(nil)
	api.SetPoEParentSource(poeParentsProbe{producer: c.st.producer, durable: durable})
	t.Cleanup(func() {
		api.SetWalletTransferMempool(nil)
		api.SetMiningAccountProbe(nil)
		api.SetPoEParentSource(nil)
	})
	auth, err := api.NewAuthManager()
	if err != nil {
		t.Fatal(err)
	}
	h := api.NewHandlers(auth, api.NewUserStore(), node, hl2poeStorage{}, logging.NewSilentLogger(), "", false, 0, "", "", false, 0, false, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/chain/parents", h.ChainParentsHandler)
	mux.HandleFunc("/api/v1/wallet/submit-signed", h.SubmitSignedTransaction)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	getParents := func() api.PoEParentsResponse {
		t.Helper()
		resp, err := http.Get(srv.URL + "/api/v1/chain/parents?limit=4")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/v1/chain/parents: %d %s", resp.StatusCode, body)
		}
		var p api.PoEParentsResponse
		if err := json.Unmarshal(body, &p); err != nil {
			t.Fatalf("decode parents: %v %s", err, body)
		}
		return p
	}
	post := func(env []byte) (int, string) {
		t.Helper()
		resp, err := http.Post(srv.URL+"/api/v1/wallet/submit-signed", "application/json", bytes.NewReader(env))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	p := getParents()
	if p.Tip != act-1 || p.PoEActivationHeight != act || !p.PoEActive || len(p.Parents) != 2 {
		t.Fatalf("parents before activation: %+v", p)
	}

	// No parents: 422, nothing queued.
	before := c.st.pool.Size()
	if code, body := post(hl2poeEnvelope(t, mallory, "hl2poe-http-noparents-01", 1, []string{})); code != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "/api/v1/chain/parents") {
		t.Fatalf("parent-less transfer: %d %s", code, body)
	}
	if c.st.pool.Size() != before {
		t.Fatal("the refused transfer was queued")
	}
	// Parents from the endpoint: accepted.
	good := "hl2poe-http-parents-0001"
	if code, body := post(hl2poeEnvelope(t, alice, good, 1, p.Parents)); code != http.StatusAccepted {
		t.Fatalf("transfer with served parents: %d %s", code, body)
	}

	// A parent-less transfer that reaches the mempool without the admission
	// layer is dropped by the producer at the first enforced height.
	bypass := hl2poeTransfer(t, mallory, "hl2poe-bypass-noparent1", 1, []string{})
	if err := c.st.pool.Add(bypass); err != nil {
		t.Fatal(err)
	}
	for _, a := range hl1rSenders {
		acc, _ := c.st.accounts.Get(a)
		if err := c.st.pool.Add(&mempool.Tx{ID: fmt.Sprintf("hl1r-%s-%d", a, acc.Nonce), Sender: a, Recipient: a, Nonce: acc.Nonce}); err != nil {
			t.Fatal(err)
		}
	}
	blk, err := c.st.producer.ProduceBlock()
	if err != nil {
		t.Fatal(err)
	}
	if blk.Height != act || !hl2poeHasTx(blk, good) || hl2poeHasTx(blk, bypass.ID) {
		t.Fatalf("block %d: transfer included %v, bypass included %v", blk.Height, hl2poeHasTx(blk, good), hl2poeHasTx(blk, bypass.ID))
	}
	if r, ok := c.st.receipts.Get(good); !ok || r.Status != chain.ReceiptSuccess {
		t.Fatalf("receipt of the accepted transfer: %+v", r)
	}
	if r, ok := c.st.receipts.Get(bypass.ID); !ok || r.Status != chain.ReceiptFailed || !strings.Contains(r.Error, poe.ErrParentCount.Error()) {
		t.Fatalf("receipt of the bypassing transfer: %+v", r)
	}
	if len(c.causes) != 0 {
		t.Fatalf("HL1 fail-stop causes: %q", c.causes)
	}

	// After activation the endpoint serves the new tip; never above the
	// durable tip.
	p = getParents()
	if p.Tip != act || len(p.Parents) != 2 {
		t.Fatalf("parents after activation: %+v", p)
	}
	durable.Store(act - 1)
	p = getParents()
	if p.Tip != act-1 {
		t.Fatalf("parents tip %d above the durable tip %d", p.Tip, act-1)
	}
	for _, r := range p.Recent {
		if r.Height > act-1 {
			t.Fatalf("served %s at height %d above the durable tip", r.ID, r.Height)
		}
	}
}
