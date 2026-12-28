package networking

import (
	"context"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/internal/logging"
	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/multiformats/go-multiaddr"
)

// The production host dials TCP only: an advertised QUIC, WebTransport,
// WebSocket or WebRTC-direct address has no transport, so no DTLS (pion/dtls)
// or QUIC handshake is ever started (Dependabot #201).
func TestProductionHostDialsTCPOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, err := SetupLibP2PWithOptions(ctx, logging.NewSilentLogger(), SetupOptions{BindAddress: "127.0.0.1"})
	if err != nil {
		t.Fatalf("SetupLibP2PWithOptions: %v", err)
	}
	defer n.Close()
	sw, ok := n.Host.Network().(*swarm.Swarm)
	if !ok {
		t.Fatalf("host network is %T, want *swarm.Swarm", n.Host.Network())
	}
	const certhash = "uEiDDq4_xNyDorZBH3TlGazyJdOWSwvo4PUo5YHFMrvDE8g"
	refused := []string{
		"/ip4/203.0.113.7/udp/4001/quic-v1",
		"/ip4/203.0.113.7/udp/4001/quic-v1/webtransport/certhash/" + certhash,
		"/ip4/203.0.113.7/udp/4001/webrtc-direct/certhash/" + certhash,
		"/ip4/203.0.113.7/tcp/4001/ws",
	}
	for _, s := range refused {
		a := multiaddr.StringCast(s)
		if tr := sw.TransportForDialing(a); tr != nil {
			t.Errorf("%s: host can dial it with %T; want no transport", s, tr)
		}
	}
	if tr := sw.TransportForDialing(multiaddr.StringCast("/ip4/203.0.113.7/tcp/4001")); tr == nil {
		t.Fatal("host has no TCP transport")
	}
}

// A peer that still runs the go-libp2p default stack (the previous release)
// connects to the TCP-only host, and the TCP-only host connects to it, over
// the same security and muxer negotiation as before.
func TestTCPOnlyHostInteroperatesWithDefaultTransportPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	n, err := SetupLibP2PWithOptions(ctx, logging.NewSilentLogger(), SetupOptions{BindAddress: "127.0.0.1"})
	if err != nil {
		t.Fatalf("SetupLibP2PWithOptions: %v", err)
	}
	defer n.Close()

	old, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatalf("default-transport peer: %v", err)
	}
	defer old.Close()

	// Old peer dials the new host.
	if err := old.Connect(ctx, peer.AddrInfo{ID: n.Host.ID(), Addrs: n.Host.Addrs()}); err != nil {
		t.Fatalf("default-transport peer -> TCP-only host: %v", err)
	}
	_ = old.Network().ClosePeer(n.Host.ID())
	deadline := time.Now().Add(5 * time.Second)
	for len(n.Host.Network().ConnsToPeer(old.ID())) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	// New host dials the old peer.
	if err := n.Host.Connect(ctx, peer.AddrInfo{ID: old.ID(), Addrs: old.Addrs()}); err != nil {
		t.Fatalf("TCP-only host -> default-transport peer: %v", err)
	}
	conns := n.Host.Network().ConnsToPeer(old.ID())
	if len(conns) == 0 {
		t.Fatal("no connection after dial")
	}
	for _, c := range conns {
		if _, err := c.RemoteMultiaddr().ValueForProtocol(multiaddr.P_TCP); err != nil {
			t.Errorf("connection over %s, want TCP", c.RemoteMultiaddr())
		}
	}
}
