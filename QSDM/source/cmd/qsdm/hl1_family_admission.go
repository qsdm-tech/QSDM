package main

import (
	"errors"
	"fmt"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// hl1_family_admission.go: a producer that pays legacy mining rewards takes no
// transaction into its pool that its own family audit (I7) would refuse.
//
// The audit runs on a block after it was sealed, and a family it does not know
// trips FREEZE: rewards stop until an operator steps in. A family that has a
// submit route and an applier but no place in the audit must therefore never
// reach a block here. The audit itself decides, on a block that holds only the
// transaction, so the two can never disagree.

var errHL1TxFamily = errors.New("this block producer does not accept this kind of transaction")

// hl1FamilyAdmission returns the check for policy; tip is the height of the
// last block.
func hl1FamilyAdmission(policy legacymining.TxFamilyPolicy, tip func() uint64) func(*mempool.Tx) error {
	return func(tx *mempool.Tx) error {
		if tx == nil {
			return errHL1TxFamily
		}
		probe := &chain.Block{Height: tip() + 1, Transactions: []*mempool.Tx{tx}}
		if len(legacymining.AuditTxFamiliesWith(probe, policy)) > 0 {
			return fmt.Errorf("%w (contract %q)", errHL1TxFamily, tx.ContractID)
		}
		return nil
	}
}
