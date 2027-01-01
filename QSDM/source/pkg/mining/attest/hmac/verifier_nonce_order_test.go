package hmac

import (
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/attest/archcheck"
)

// A proof that any check refuses leaves the challenge nonce unused, so the
// same bundle with an honest gpu_arch (a field outside the signed bundle) is
// still accepted afterwards, once.
func TestVerify_RefusedArchLeavesNonceUnused(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	reg, p, _ := buildFixture(t, now)
	v := NewVerifier(reg)
	v.NonceStore = NewInMemoryNonceStore(2 * mining.FreshnessWindow)

	altered := p
	altered.Attestation.GPUArch = "hopper"
	mustReject(t, v.VerifyAttestation(altered, now), archcheck.ErrArchGPUNameMismatch)
	altered.Attestation.GPUArch = "no-such-arch"
	mustReject(t, v.VerifyAttestation(altered, now), mining.ErrAttestationSignatureInvalid)

	if err := v.VerifyAttestation(p, now); err != nil {
		t.Fatalf("honest proof after refused copies: %v", err)
	}
	mustReject(t, v.VerifyAttestation(p, now), mining.ErrAttestationNonceMismatch)
}

// The same for the deny-list: the refusal must not claim the nonce.
func TestVerify_DeniedGPULeavesNonceUnused(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	reg, p, _ := buildFixture(t, now)
	v := NewVerifier(reg)
	v.NonceStore = NewInMemoryNonceStore(2 * mining.FreshnessWindow)

	v.DenyList = SubstringDenyList{Substrings: []string{"RTX 4090"}}
	mustReject(t, v.VerifyAttestation(p, now), mining.ErrAttestationSignatureInvalid)
	v.DenyList = EmptyDenyList{}
	if err := v.VerifyAttestation(p, now); err != nil {
		t.Fatalf("the nonce was claimed by a refused proof: %v", err)
	}
}
