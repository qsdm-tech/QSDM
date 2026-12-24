package storage

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/blackbeardONE/QSDM/pkg/security"
	"github.com/klauspost/compress/zstd"
)

// txRowKey is NOT a secret. It is a constant in public source, so the AES-GCM
// layer around a stored transaction gives no confidentiality at all: anyone who
// can read a node's database can read its transactions. They are public ledger
// data; wallet keys are never in these rows. Protect the database file with the
// operating system's permissions (and disk encryption, if wanted).
//
// The layer stays for now because released nodes can read only rows that have
// it, and a node must be able to go back to the release before. openTxRow
// already reads rows without it, so a later release can stop adding it.
var txRowKey = []byte("0123456789abcdef0123456789abcdef")

var errTxRow = errors.New("not a stored transaction")

// sealTxRow makes the stored form of a transaction.
func sealTxRow(plain []byte) ([]byte, error) {
	sealed, err := security.Encrypt(txRowKey, plain)
	if err != nil {
		return nil, err
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression))
	if err != nil {
		return nil, fmt.Errorf("zstd init: %w", err)
	}
	defer enc.Close()
	return enc.EncodeAll(sealed, nil), nil
}

// openTxRow reverses sealTxRow. It also reads a row that is only compressed,
// provided it holds JSON.
func openTxRow(row []byte) ([]byte, error) {
	dec, err := zstd.NewReader(nil)
	if err != nil {
		return nil, fmt.Errorf("zstd init: %w", err)
	}
	defer dec.Close()
	data, err := dec.DecodeAll(row, nil)
	if err != nil {
		return nil, fmt.Errorf("decompress: %w", err)
	}
	if plain, err := security.Decrypt(txRowKey, data); err == nil {
		return plain, nil
	}
	if json.Valid(data) {
		return data, nil
	}
	return nil, errTxRow
}
