package storage

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestTxRowReadsBothForms(t *testing.T) {
	plain := []byte(`{"id":"t1","sender":"alice","recipient":"bob","amount":3}`)
	row, err := sealTxRow(plain)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openTxRow(row); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("own row: %q %v", got, err)
	}
	enc, _ := zstd.NewWriter(nil)
	if got, err := openTxRow(enc.EncodeAll(plain, nil)); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("compressed only: %q %v", got, err)
	}
	for name, bad := range map[string][]byte{
		"not compressed": plain,
		"not JSON":       enc.EncodeAll([]byte("hello"), nil),
		"empty":          enc.EncodeAll(nil, nil),
		"cut short":      row[:len(row)-3],
	} {
		if got, err := openTxRow(bad); err == nil {
			t.Errorf("%s was read as %q", name, got)
		}
	}
}

// A row written by a released node (v0.4.x) must stay readable.
func TestTxRowReadsAReleasedNodesRow(t *testing.T) {
	row, err := hex.DecodeString(releasedRow)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openTxRow(row); err != nil || string(got) != `{"id":"r1","sender":"alice","recipient":"bob","amount":1}` {
		t.Fatalf("%q %v", got, err)
	}
}

// releasedRow was written by the storage code of public main at 7edb6af6.
const releasedRow = "28b52ffd0400a9020022173b94b68491248cff4f6e759fbcf2567d6c2513f8cc25917bcb68eb35733a1f98173d6ceb52a00f5c4a2d966def9ede81329b058b458664b5d6cdb0bbc9d0aed45203b2047bfa26d0bf61421ced94929af3dff9a28aaae1"
