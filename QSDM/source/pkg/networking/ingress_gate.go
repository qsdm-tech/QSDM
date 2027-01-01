package networking

import "time"

// ingress_gate.go: the cheap checks of the POL, BFT and evidence gossip
// handlers, before any signature is verified: "was this handled already?" and
// "is this author over its quota?".
//
// Both used to scan everything the handler remembered, on every message and
// under its lock: 50,000 to 100,000 seen entries plus every author's window.
// Entries arrive in time order, so expired ones are always at the front of the
// list: each entry is now added once and dropped once, whatever the size.
type ingressGate struct {
	ttl        time.Duration // a handled message is forgotten after this
	window     time.Duration // the quota window
	maxSeen    int
	maxPerPeer int

	seen  map[string]struct{}
	order []ingressSeen // oldest first; order[head:] are the entries in seen
	head  int

	peers     map[string][]time.Time // times of the counted messages, oldest first
	nextSweep time.Time
}

type ingressSeen struct {
	id string
	at time.Time
}

func newIngressGate(maxSeen int, ttl, window time.Duration, maxPerPeer int) *ingressGate {
	return &ingressGate{
		ttl: ttl, window: window, maxSeen: maxSeen, maxPerPeer: maxPerPeer,
		seen:  make(map[string]struct{}),
		peers: make(map[string][]time.Time),
	}
}

// handled reports whether id was marked within the ttl.
func (g *ingressGate) handled(id string, now time.Time) bool {
	for g.head < len(g.order) && now.Sub(g.order[g.head].at) > g.ttl {
		g.dropOldest()
	}
	_, ok := g.seen[id]
	return ok
}

// mark remembers id, and forgets the oldest entries above maxSeen.
func (g *ingressGate) mark(id string, now time.Time) {
	if _, ok := g.seen[id]; ok {
		return
	}
	g.seen[id] = struct{}{}
	g.order = append(g.order, ingressSeen{id, now})
	for len(g.seen) > g.maxSeen {
		g.dropOldest()
	}
}

func (g *ingressGate) dropOldest() {
	delete(g.seen, g.order[g.head].id)
	g.order[g.head] = ingressSeen{}
	g.head++
	// Give the used front back once it is at least half of the list, so the
	// copy costs no more than the drops that led to it.
	if g.head >= 1024 && g.head*2 >= len(g.order) {
		n := copy(g.order, g.order[g.head:])
		clear(g.order[n:])
		g.order, g.head = g.order[:n], 0
	}
}

// allow counts one message of peer against its quota and reports whether it
// is within it. A refused message is not counted.
func (g *ingressGate) allow(peer string, now time.Time) bool {
	if g.maxPerPeer <= 0 {
		return true
	}
	// Authors that went quiet are forgotten once per window, not per message.
	if !now.Before(g.nextSweep) {
		for p, times := range g.peers {
			if len(times) == 0 || now.Sub(times[len(times)-1]) > g.window {
				delete(g.peers, p)
			}
		}
		g.nextSweep = now.Add(g.window)
	}
	times := g.peers[peer]
	old := 0
	for old < len(times) && now.Sub(times[old]) > g.window {
		old++
	}
	if old > 0 {
		times = append(times[:0], times[old:]...)
	}
	ok := len(times) < g.maxPerPeer
	if ok {
		times = append(times, now)
	}
	g.peers[peer] = times
	return ok
}
