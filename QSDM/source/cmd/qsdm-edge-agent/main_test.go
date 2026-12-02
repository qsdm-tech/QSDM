package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

func TestAgentRelayURLPrefersNewFieldAndSupportsLegacyCoordinator(t *testing.T) {
	if got := agentRelayURL(agentFileConfig{Relay: "http://relay:7740", Coordinator: "http://old:7740"}); got != "http://relay:7740" {
		t.Fatalf("relay URL = %q", got)
	}
	if got := agentRelayURL(agentFileConfig{Coordinator: "http://legacy:7740"}); got != "http://legacy:7740" {
		t.Fatalf("legacy coordinator URL = %q", got)
	}
}

func TestResolveRelayTokenPathsSeparatesMotherHive(t *testing.T) {
	agent, mother, err := resolveRelayTokenPaths("", "agent.token", "mother.token")
	if err != nil {
		t.Fatal(err)
	}
	if agent != "agent.token" || mother != "mother.token" {
		t.Fatalf("unexpected token paths agent=%q mother=%q", agent, mother)
	}

	if _, _, err := resolveRelayTokenPaths("legacy.token", "", ""); err == nil {
		t.Fatal("a single legacy token file was accepted as the Mother Hive credential")
	}
	agent, mother, err = resolveRelayTokenPaths("legacy.token", "", "mother.token")
	if err != nil || agent != "legacy.token" || mother != "mother.token" {
		t.Fatalf("legacy agent path with a Mother Hive file = %q %q %v", agent, mother, err)
	}
	if _, _, err := resolveRelayTokenPaths("", "same.token", "./same.token"); err == nil {
		t.Fatal("the same file was accepted for both credentials")
	}
	if err := requireDistinctRelayTokens([]byte("0123456789abcdef0123456789abcdef"), []byte("0123456789abcdef0123456789abcdef")); err == nil {
		t.Fatal("equal agent and Mother Hive tokens were accepted")
	}
}

func TestResolveRelayTokenPathsRequiresAgentCredential(t *testing.T) {
	if _, _, err := resolveRelayTokenPaths("", "", "mother.token"); err == nil {
		t.Fatal("Mother Hive token without an agent token was accepted")
	}
}

func TestComputeGatewayClientUsesBearerTokenOnLoopback(t *testing.T) {
	token := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tokenFile := filepath.Join(t.TempDir(), "compute.token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"qsdm-compute-gateway/v1","jobs":[]}`))
	}))
	defer server.Close()

	if err := computeGatewayJSON(http.MethodGet, server.URL, "/v1/jobs", tokenFile, nil); err != nil {
		t.Fatal(err)
	}
}

func TestComputeGatewayClientRejectsNonLoopbackAddress(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "compute.token")
	if err := os.WriteFile(tokenFile, []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := computeGatewayJSON(http.MethodGet, "https://example.com", "/v1/jobs", tokenFile, nil); err == nil {
		t.Fatal("compute client accepted a non-loopback gateway")
	}
}

func TestDefaultComputeGatewayTokenFileUsesHiveApplicationData(t *testing.T) {
	t.Setenv("QSDM_COMPUTE_GATEWAY_TOKEN_FILE", "")
	want := filepath.Join("QSDM-Hive", "namespace", "qsdm-mother-hive", "compute-gateway.token")
	if got := defaultComputeGatewayTokenFile(); !strings.HasSuffix(got, want) {
		t.Fatalf("default Compute Gateway token path = %q, want suffix %q", got, want)
	}
}

func TestRelayIDIsDomainSeparatedHashOfPublicKey(t *testing.T) {
	publicKey, _, err := mldsa87.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := publicKey.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	encoded := hex.EncodeToString(raw)
	want := sha256.Sum256(append([]byte("QSDM-EDGE-RELAY-ID\x00"), raw...))
	plain := sha256.Sum256(raw)
	var out bytes.Buffer
	if err := runRelayID([]string{"--public-key", encoded}, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != hex.EncodeToString(want[:]) || got == hex.EncodeToString(plain[:]) {
		t.Fatalf("relay-id = %s", got)
	}
	file := filepath.Join(t.TempDir(), "relay.pub")
	if err := os.WriteFile(file, []byte(strings.ToUpper(encoded)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runRelayID([]string{"--public-key-file", file}, &out); err != nil || strings.TrimSpace(out.String()) != hex.EncodeToString(want[:]) {
		t.Fatalf("relay-id from file = %q, %v", out.String(), err)
	}
	for _, args := range [][]string{nil, {"--public-key", encoded, "--public-key-file", file}, {"--public-key", "abcd"}} {
		if err := runRelayID(args, &out); err == nil {
			t.Fatalf("relay-id %v accepted", args)
		}
	}
}
