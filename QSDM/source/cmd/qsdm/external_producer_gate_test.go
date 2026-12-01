package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/producerpolicy"
)

// The boot refuses a follower that would accept a block from anyone;
// producers, configured followers and the explicit test-network opt-in start
// as before.
func TestExternalProducerGateErr(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		localProduction, enforced, anyOpen bool
		refused                            bool
	}{
		{"follower, nothing configured", false, false, false, true},
		{"follower, schedule or pinned producer", false, true, false, false},
		{"follower, test-network opt-in", false, false, true, false},
		{"solo or network producer, nothing configured", true, false, false, false},
		{"producer with a schedule", true, true, false, false},
	} {
		err := externalProducerGateErr(tc.localProduction, tc.enforced, tc.anyOpen)
		if refused := errors.Is(err, errExternalProducerGateOpen); refused != tc.refused {
			t.Fatalf("%s: err = %v, want refused=%v", tc.name, err, tc.refused)
		}
	}
	if msg := errExternalProducerGateOpen.Error(); !strings.Contains(msg, "producer_transition") ||
		!strings.Contains(msg, "authorized_block_producers") || !strings.Contains(msg, allowAnyBlockProducerEnv) {
		t.Fatalf("the refusal must name the settings that fix it: %s", msg)
	}
}

// What the gate sees for the published full-node configuration (a schedule
// and a pinned producer) and for the compiled defaults.
func TestExternalProducerGateErrOnProducerState(t *testing.T) {
	fresh := func() *chain.BlockProducer {
		return chain.NewBlockProducer(mempool.New(mempool.DefaultConfig()), chain.NewAccountStore(), chain.DefaultProducerConfig())
	}
	defaults := fresh()
	if err := externalProducerGateErr(false, defaults.ExternalProducerGateEnforced(), false); !errors.Is(err, errExternalProducerGateOpen) {
		t.Fatalf("compiled defaults must be refused for a follower: %v", err)
	}
	pinned := fresh()
	pinned.SetAuthorizedBlockProducers([]string{strings.Repeat("ab", 32)})
	if err := externalProducerGateErr(false, pinned.ExternalProducerGateEnforced(), false); err != nil {
		t.Fatalf("a pinned producer must start: %v", err)
	}
	scheduled := fresh()
	p := &producerpolicy.Transition{Version: 2, HistoricalPrefixBytes: 1, HistoricalPrefixSHA256: strings.Repeat("cd", 32),
		Epochs: []producerpolicy.Epoch{{FromHeight: 1, ProducerID: strings.Repeat("01", 32)},
			{FromHeight: 3, ProducerID: strings.Repeat("02", 32), CheckpointHash: strings.Repeat("03", 32)}}}
	if err := scheduled.SetProducerTransition(p); err != nil {
		t.Fatal(err)
	}
	if err := externalProducerGateErr(false, scheduled.ExternalProducerGateEnforced(), false); err != nil {
		t.Fatalf("a scheduled follower must start: %v", err)
	}
}

// The compiled defaults (no config file, no producer role): main() refuses to
// start the follower with exit 78, which systemd does not restart, and names
// the settings that fix it.
func TestHL1BootOpenProducerGateExits78(t *testing.T) {
	if testing.Short() {
		t.Skip("process-level boot test")
	}
	// Three free loopback ports, released for the child to bind.
	var p []int
	var held []net.Listener
	for len(p) < 3 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, l)
		p = append(p, l.Addr().(*net.TCPAddr).Port)
	}
	for _, l := range held {
		_ = l.Close()
	}
	code, out := hl1RunMain(t, t.TempDir(),
		fmt.Sprintf("API_PORT=%d", p[0]), fmt.Sprintf("DASHBOARD_PORT=%d", p[1]), fmt.Sprintf("NETWORK_PORT=%d", p[2]),
		"QSDM_API_BIND_ADDRESS=127.0.0.1", "QSDM_DASHBOARD_BIND_ADDRESS=127.0.0.1", "QSDM_NETWORK_BIND_ADDRESS=127.0.0.1")
	if code != legacymining.ExitFatalRestore || !strings.Contains(out, "external block producer gate") ||
		!strings.Contains(out, "authorized_block_producers") {
		t.Fatalf("exit = %d, want 78 naming the producer gate\n%s", code, out)
	}
}

// main() runs the gate after the producer role is known and before the chain
// is restored, and refuses with exit 78 (fatalRestore).
func TestExternalProducerGateWiredInMain(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	role := strings.Index(text, "localBlockProduction := productionRole.localProductionEnabled()")
	gate := strings.Index(text, "externalProducerGateErr(localBlockProduction, adminProducer.ExternalProducerGateEnforced(), allowAnyBlockProducer)")
	refuse := strings.Index(text, `fatalRestore("external block producer gate: %v", gateErr)`)
	restore := strings.Index(text, "adminProducer.RestoreVerifiedChain(")
	if role < 0 || gate < 0 || refuse < 0 || restore < 0 || !(role < gate && gate < refuse && refuse < restore) {
		t.Fatalf("gate not wired between the role and the chain restore: role %d gate %d refuse %d restore %d", role, gate, refuse, restore)
	}
}
