package main

import "errors"

// allowAnyBlockProducerEnv is the explicit opt-in for an isolated test network
// whose followers pin no producer. Never set it on a node that follows the
// public chain.
const allowAnyBlockProducerEnv = "QSDM_ALLOW_ANY_BLOCK_PRODUCER"

// errExternalProducerGateOpen refuses the boot of a node that appends blocks it
// did not make (block gossip, BFT commit, HTTP chain sync) while it does not
// know who may make them: no [consensus.producer_transition] table and an empty
// [consensus] authorized_block_producers.
//
// Every node that follows the public network carries the block-maker schedule
// (fullnode-core.toml and install-full-node.sh write it; RUN_A_FULL_NODE.md),
// and the producer roles never append an external block (hl1ExternalAppend),
// so this refuses only a follower that would accept a block from any maker.
var errExternalProducerGateOpen = errors.New("this node appends blocks from other nodes but has no block-maker schedule ([consensus.producer_transition]) and no pinned producer ([consensus] authorized_block_producers), so it would accept a block from anyone: copy the schedule from qsdm.tech/fullnode.html (QSDM/docs/docs/RUN_A_FULL_NODE.md), pin your own producer on a private network, or set " + allowAnyBlockProducerEnv + "=true on an isolated test network only")

// externalProducerGateErr is the boot check. localProduction: the solo or
// network-producer role, which never appends an external block. gateEnforced:
// BlockProducer.ExternalProducerGateEnforced (a transition or a non-empty
// allowlist). allowAny: the explicit test-network opt-in.
func externalProducerGateErr(localProduction, gateEnforced, allowAny bool) error {
	if localProduction || gateEnforced || allowAny {
		return nil
	}
	return errExternalProducerGateOpen
}
