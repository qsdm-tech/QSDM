package api

import (
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync/atomic"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/envcompat"
)

const recoverySignedTransfersEnv = "QSDM_RECOVERY_SIGNED_TRANSFERS_ENABLED"
const recoverySignedTransferPath = "/api/v1/wallet/submit-signed"
const miningCanarySubmitPath = "/api/v1/mining/submit"

// recoveryTaskActionsEnv opts the signed-transfers-only recovery policy into
// one more exact write route: the signed task-action submit. It is off by
// default and only valid together with QSDM_RECOVERY_SIGNED_TRANSFERS_ENABLED.
// Stream actions and every other write stay closed.
const recoveryTaskActionsEnv = "QSDM_RECOVERY_TASK_ACTIONS_ENABLED"
const recoveryTaskActionPath = "/api/v1/tasks/actions/submit-signed"

// HL2EnrollmentOpenEnv opts the recovery policy into the exact
// canonical POST /api/v1/mining/enroll and POST /api/v1/mining/unenroll. It
// is off by default and only valid together with
// QSDM_RECOVERY_SIGNED_TRANSFERS_ENABLED=1. cmd/qsdm reads the same value
// (HL2EnrollmentOpen) to install the producer's enrollment submitter and
// the I7 enrollment policy.
const HL2EnrollmentOpenEnv = "QSDM_HL2_ENROLLMENT_OPEN"
const hl2EnrollPath = "/api/v1/mining/enroll"
const hl2UnenrollPath = "/api/v1/mining/unenroll"

// miningCanaryAdmission holds the predicate installed by
// SetMiningCanaryAdmission; nil means closed.
var miningCanaryAdmission atomic.Pointer[func() bool]

// SetMiningCanaryAdmission installs the HL1 mining canary admission predicate
// (design rev 4 §4.1 step 2), normally the legacy-mining Guard's
// AdmissionOpen. While it returns true, the signed-transfers-only recovery
// policy also admits the exact canonical POST /api/v1/mining/submit. The
// predicate runs on every such request. nil removes it, which closes the
// route again; it is closed by default. Other policies are unaffected: a
// read-only follower still refuses the route, and an unrestricted API already
// admits it.
func SetMiningCanaryAdmission(open func() bool) {
	if open == nil {
		miningCanaryAdmission.Store(nil)
		return
	}
	miningCanaryAdmission.Store(&open)
}

func miningCanaryAdmissionOpen() bool {
	open := miningCanaryAdmission.Load()
	return open != nil && (*open)()
}

// followerWriteAdmission is captured at server construction so changing the
// environment cannot change the admission policy of a running server.
type followerWriteAdmission struct {
	readOnly                bool
	recoverySignedTransfers bool
	// recoveryTaskActions admits the exact canonical
	// POST /api/v1/tasks/actions/submit-signed under the recovery policy.
	recoveryTaskActions bool
	// hl2Enrollment admits the exact canonical POST /api/v1/mining/enroll
	// and /unenroll under the recovery policy.
	hl2Enrollment bool
}

func loadFollowerWriteAdmission() (followerWriteAdmission, error) {
	policy := followerWriteAdmission{
		readOnly: envcompat.Truthy("QSDM_API_READ_ONLY", "QSDM_API_READ_ONLY"),
	}
	taskActions, err := explicitBoolEnv(recoveryTaskActionsEnv)
	if err != nil {
		return followerWriteAdmission{}, err
	}
	enrollOpen, err := explicitBoolEnv(HL2EnrollmentOpenEnv)
	if err != nil {
		return followerWriteAdmission{}, err
	}
	switch strings.ToLower(envcompat.Lookup(recoverySignedTransfersEnv, recoverySignedTransfersEnv)) {
	case "", "0", "false":
		if taskActions {
			return followerWriteAdmission{}, fmt.Errorf("%s requires %s=1", recoveryTaskActionsEnv, recoverySignedTransfersEnv)
		}
		if enrollOpen {
			return followerWriteAdmission{}, fmt.Errorf("%s requires %s=1", HL2EnrollmentOpenEnv, recoverySignedTransfersEnv)
		}
		return policy, nil
	case "1", "true":
		policy.recoverySignedTransfers = true
		policy.recoveryTaskActions = taskActions
		policy.hl2Enrollment = enrollOpen
	default:
		return followerWriteAdmission{}, fmt.Errorf("%s must be 1, true, 0, or false", recoverySignedTransfersEnv)
	}
	if !policy.readOnly {
		return followerWriteAdmission{}, fmt.Errorf("%s requires QSDM_API_READ_ONLY=1", recoverySignedTransfersEnv)
	}
	if !envcompat.Truthy("QSDM_NETWORK_BLOCK_PRODUCER", "QSDM_NETWORK_BLOCK_PRODUCER") {
		return followerWriteAdmission{}, fmt.Errorf("%s requires QSDM_NETWORK_BLOCK_PRODUCER=1", recoverySignedTransfersEnv)
	}
	return policy, nil
}

// explicitBoolEnv accepts exactly 1/true/0/false (or unset), like the
// recovery switch itself.
func explicitBoolEnv(name string) (bool, error) {
	switch strings.ToLower(envcompat.Lookup(name, name)) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be 1, true, 0, or false", name)
	}
}

// ValidateRecoverySignedTransfersEnvironment is called before node state or
// listeners are initialized. A follower, or an unrestricted API, must not
// accidentally advertise the restricted producer recovery mode.
func ValidateRecoverySignedTransfersEnvironment() error {
	_, err := loadFollowerWriteAdmission()
	return err
}

// HL2EnrollmentOpen reports whether the recovery policy admits the
// enrollment routes (QSDM_HL2_ENROLLMENT_OPEN=1 with the recovery policy).
// It fails exactly when ValidateRecoverySignedTransfersEnvironment does.
func HL2EnrollmentOpen() (bool, error) {
	policy, err := loadFollowerWriteAdmission()
	if err != nil {
		return false, err
	}
	return policy.hl2Enrollment, nil
}

// FollowerReadOnlyMiddleware prevents a synchronized network follower from
// acknowledging ledger writes it cannot seal. Session management and
// node-local trust telemetry remain available because they do not mutate the
// shared ledger. The default follower policy never permits signed transfers.
func FollowerReadOnlyMiddleware(enabled bool) func(http.Handler) http.Handler {
	return (followerWriteAdmission{readOnly: enabled}).middleware
}

func (policy followerWriteAdmission) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if policy.recoverySignedTransfers {
			w.Header().Set("X-QSDM-Write-Admission", "signed-transfers-only")
		}
		allowed := !policy.readOnly || followerReadOnlyAllows(r.Method, r.URL.Path)
		if policy.recoverySignedTransfers {
			allowed = recoverySignedTransfersAllows(r) ||
				(policy.recoveryTaskActions && isRecoveryTaskActionRequest(r)) ||
				(isPulseSubmitRequest(r) && pulseSubmitConfigured())
			if policy.hl2Enrollment {
				if route := hl2EnrollmentRoute(r); route >= 0 {
					rec := &hl2StatusRecorder{ResponseWriter: w, code: http.StatusOK}
					next.ServeHTTP(rec, r)
					hl2RecordEnrollmentHTTP(route, rec.code)
					return
				}
			}
		}
		if allowed {
			next.ServeHTTP(w, r)
			return
		}
		if policy.recoverySignedTransfers {
			w.Header().Set("X-QSDM-Node-Role", "recovery-producer")
			writeErrorResponse(w, http.StatusServiceUnavailable,
				"QSDM recovery allows only signed wallet transfers; other ledger writes remain paused")
			return
		}
		w.Header().Set("X-QSDM-Node-Role", "network-follower")
		writeErrorResponse(w, http.StatusServiceUnavailable,
			"network follower is read-only; send state-changing requests to the authoritative QSDM Core")
	})
}

// Recovery admission is intentionally stricter than the legacy follower policy:
// unknown mutation routes (including administrative routes) fail closed, and
// mux path normalization must not turn a rejected alias into an allowed write.
func recoverySignedTransfersAllows(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if !isCanonicalRecoveryPath(r) {
		return false
	}
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/api/v1/auth/login", "/api/v1/auth/register", "/api/v1/auth/logout", "/api/v1/monitoring/ngc-proof":
			return true
		}
	}
	if isMiningCanarySubmitRequest(r) {
		return miningCanaryAdmissionOpen()
	}
	return isRecoverySignedTransferRequest(r)
}

func isCanonicalRecoveryPath(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/") && path.Clean(r.URL.Path) == r.URL.Path &&
		(r.URL.RawPath == "" || r.URL.RawPath == r.URL.Path) &&
		r.URL.EscapedPath() == r.URL.Path
}

func isRecoverySignedTransferRequest(r *http.Request) bool {
	// Path is already URL-decoded. Check RawPath as well: EscapedPath falls
	// back to Path when RawPath is invalid, which must not create an alias.
	return r.Method == http.MethodPost && r.URL.Path == recoverySignedTransferPath &&
		(r.URL.RawPath == "" || r.URL.RawPath == recoverySignedTransferPath) &&
		r.URL.EscapedPath() == recoverySignedTransferPath
}

// isRecoveryTaskActionRequest applies the checks of
// isRecoverySignedTransferRequest to the signed task-action submit route. It
// matches only the exact canonical path: no prefix, trailing slash, query-free
// alias, or percent-encoded variant, and only POST. The stream action route
// is a different path and stays closed.
func isRecoveryTaskActionRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == recoveryTaskActionPath &&
		(r.URL.RawPath == "" || r.URL.RawPath == recoveryTaskActionPath) &&
		r.URL.EscapedPath() == recoveryTaskActionPath
}

// hl2EnrollmentRoute returns 0 for the exact canonical POST
// /api/v1/mining/enroll, 1 for /unenroll, and -1 for anything else (any
// other method, a prefix, trailing slash, percent-encoded or dot-segment
// alias), with the checks of isRecoverySignedTransferRequest.
func hl2EnrollmentRoute(r *http.Request) int {
	if r.Method != http.MethodPost {
		return -1
	}
	for i, p := range [...]string{hl2EnrollPath, hl2UnenrollPath} {
		if r.URL.Path == p && (r.URL.RawPath == "" || r.URL.RawPath == p) && r.URL.EscapedPath() == p {
			return i
		}
	}
	return -1
}

// isMiningCanarySubmitRequest applies the checks of
// isRecoverySignedTransferRequest to the mining submit route.
func isMiningCanarySubmitRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == miningCanarySubmitPath &&
		(r.URL.RawPath == "" || r.URL.RawPath == miningCanarySubmitPath) &&
		r.URL.EscapedPath() == miningCanarySubmitPath
}

func followerReadOnlyAllows(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if !strings.HasPrefix(path, "/api/v1/") {
		return true
	}
	if strings.HasPrefix(path, "/api/v1/auth/") {
		return true
	}
	return path == "/api/v1/monitoring/ngc-proof"
}

// pulseSubmitPath is the PULSE pool settlement submit route. Under the
// signed-transfers-only recovery policy it is admitted, exactly like
// /wallet/submit-signed, as soon as the PULSE rule is configured (a non-zero
// activation height, a release default since rc1114): every request is
// authorized by the ML-DSA signature in its body, and the handler and the
// mempool refuse it before the activation height, over a pool's fee cap, early
// reclaims and replays. rc1114 left it closed, so the hosted pool's
// settlements (posted to the producer's loopback API) and members' joins would
// all have been refused with 503. A read-only follower still refuses it.
const pulseSubmitPath = "/api/v1/pulse/submit-signed"

// isPulseSubmitRequest applies the checks of isRecoverySignedTransferRequest to
// the PULSE submit route: POST, the exact canonical path, no alias.
func isPulseSubmitRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == pulseSubmitPath &&
		(r.URL.RawPath == "" || r.URL.RawPath == pulseSubmitPath) &&
		r.URL.EscapedPath() == pulseSubmitPath
}

func pulseSubmitConfigured() bool {
	return chain.PulseParamsSnapshot().ActivationHeight > 0
}
