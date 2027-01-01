package cc

import (
	"errors"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/attest/archcheck"
	"github.com/blackbeardONE/QSDM/pkg/mining/attest/hmac"
)

// A proof that any check refuses leaves the challenge nonce unused, so the
// same bundle with an honest gpu_arch (a field outside the signed bundle) is
// still accepted afterwards, once.
func TestVerifier_RefusedArchLeavesNonceUnused(t *testing.T) {
	p, v, o := buildArchcheckProof(t, "NVIDIA H100 80GB HBM3", "hopper")
	v.nonceStore = hmac.NewInMemoryNonceStore(2 * mining.FreshnessWindow)

	altered := p
	altered.Attestation.GPUArch = "ada-lovelace"
	if err := v.VerifyAttestation(altered, o.Now); !errors.Is(err, archcheck.ErrArchCertSubjectMismatch) {
		t.Fatalf("altered gpu_arch: got %v, want ErrArchCertSubjectMismatch", err)
	}
	if err := v.VerifyAttestation(p, o.Now); err != nil {
		t.Fatalf("honest proof after a refused copy: %v", err)
	}
	if err := v.VerifyAttestation(p, o.Now); !errors.Is(err, mining.ErrAttestationNonceMismatch) {
		t.Fatalf("replay after acceptance: got %v, want ErrAttestationNonceMismatch", err)
	}
}

// The same for the firmware floor: the refusal must not claim the nonce.
func TestVerifier_RefusedFirmwareLeavesNonceUnused(t *testing.T) {
	_, p, _, v, now := buildHappyPath(t, BuildOpts{})
	v.nonceStore = hmac.NewInMemoryNonceStore(2 * mining.FreshnessWindow)

	floor := v.minFirmware
	v.minFirmware = MinFirmware{Firmware: "9999.0"}
	if err := v.VerifyAttestation(p, now); !errors.Is(err, mining.ErrAttestationSignatureInvalid) {
		t.Fatalf("below the firmware floor: got %v, want ErrAttestationSignatureInvalid", err)
	}
	v.minFirmware = floor
	if err := v.VerifyAttestation(p, now); err != nil {
		t.Fatalf("the nonce was claimed by a refused proof: %v", err)
	}
}
