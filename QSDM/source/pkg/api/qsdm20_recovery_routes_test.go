package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
)

// Exercise the real API router and recovery policy used by the producer.
func TestQSDM20SubmitThroughRecoveryProducer(t *testing.T) {
	const activation = 10
	const origin = "https://blackbeard.finance"
	t.Setenv("QSDM_API_READ_ONLY", "1")
	t.Setenv("QSDM_NETWORK_BLOCK_PRODUCER", "1")
	t.Setenv(recoverySignedTransfersEnv, "1")
	t.Setenv("QSDM_CORS_ALLOWED_ORIGINS", "")
	t.Setenv("QSDM_QSDM20_SUBMIT_ALLOWED_ORIGINS", origin)

	rig := newQSDM20APIRig(t, activation)
	t.Cleanup(rig.pool.Stop)
	wallet := rig.wallet(1)
	body, err := json.Marshal(wallet.request(t, 0, 100, createAction("WIRE", "10", "10", "none", "")))
	if err != nil {
		t.Fatal(err)
	}
	logger := logging.NewLogger(filepath.Join(t.TempDir(), "api.log"), false)
	t.Cleanup(func() { _ = logger.Close() })
	cfg := &config.Config{JWTHMACSecret: strings.Repeat("s", 32)}
	server, err := NewServer(cfg, logger, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	producer := server.SetupTestHandler()

	call := func(handler http.Handler, method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if method == http.MethodOptions {
			req.Header.Set("Access-Control-Request-Method", http.MethodPost)
			req.Header.Set("Access-Control-Request-Headers", "content-type")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	preflight := call(producer, http.MethodOptions, qsdm20SubmitPath)
	if preflight.Code < 200 || preflight.Code >= 300 ||
		preflight.Header().Get("Access-Control-Allow-Origin") != origin ||
		!strings.Contains(preflight.Header().Get("Access-Control-Allow-Methods"), "POST") ||
		!strings.Contains(strings.ToLower(preflight.Header().Get("Access-Control-Allow-Headers")), "content-type") {
		t.Fatalf("producer preflight: %d %v", preflight.Code, preflight.Header())
	}

	chain.SetQSDM20ActivationHeight(0)
	if rec := call(producer, http.MethodPost, qsdm20SubmitPath); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("submit with tokens disabled: %d %s, want recovery policy refusal", rec.Code, rec.Body.String())
	}
	chain.SetQSDM20ActivationHeight(activation)
	rig.height = activation - 1
	if rec := call(producer, http.MethodPost, qsdm20SubmitPath); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("submit below activation: %d %s, want the token handler's refusal", rec.Code, rec.Body.String())
	}
	rig.height = activation
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, qsdm20SubmitPath},
		{http.MethodPost, qsdm20SubmitPath + "/"},
		{http.MethodPost, "/api/v1/qsdm20/./submit"},
		{http.MethodPost, "/api/v1/qsdm20/%73ubmit"},
	} {
		rec := call(producer, tc.method, tc.path)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s: %d %s, want a refusal before admission", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	rec := call(producer, http.MethodPost, qsdm20SubmitPath)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit at activation: %d %s", rec.Code, rec.Body.String())
	}
	var accepted QSDM20SubmitResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	rig.commit(accepted.TxID)
	tokens := call(producer, http.MethodGet, "/api/v1/qsdm20/tokens")
	if tokens.Code != http.StatusOK || !strings.Contains(tokens.Body.String(), accepted.Token) {
		t.Fatalf("public token discovery: %d %s", tokens.Code, tokens.Body.String())
	}

	t.Setenv(recoverySignedTransfersEnv, "")
	follower, err := NewServer(cfg, logger, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec = call(follower.SetupTestHandler(), http.MethodPost, qsdm20SubmitPath)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("X-QSDM-Node-Role") != "network-follower" {
		t.Fatalf("follower submit: %d %v", rec.Code, rec.Header())
	}
}
