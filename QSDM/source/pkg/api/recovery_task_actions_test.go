package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/config"
)

func TestRecoveryTaskActionsEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, taskActions, transfers string
		wantTaskActions, wantError   bool
	}{
		{"default off", "", "1", false, false},
		{"explicit off", "0", "1", false, false},
		{"explicit false", "false", "1", false, false},
		{"numeric on", "1", "1", true, false},
		{"boolean on", "true", "true", true, false},
		{"normalized on", " TRUE ", "1", true, false},
		{"reject yes", "yes", "1", false, true},
		{"reject on", "on", "1", false, true},
		{"reject garbage", "2", "1", false, true},
		{"requires recovery mode", "1", "", false, true},
		{"requires recovery mode explicit off", "1", "0", false, true},
		{"off without recovery mode is fine", "0", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(recoveryTaskActionsEnv, tc.taskActions)
			t.Setenv(recoverySignedTransfersEnv, tc.transfers)
			t.Setenv("QSDM_API_READ_ONLY", "1")
			t.Setenv("QSDM_NETWORK_BLOCK_PRODUCER", "1")
			policy, err := loadFollowerWriteAdmission()
			if (err != nil) != tc.wantError {
				t.Fatalf("load error = %v, want error = %v", err, tc.wantError)
			}
			if err == nil && policy.recoveryTaskActions != tc.wantTaskActions {
				t.Fatalf("task actions = %v, want %v", policy.recoveryTaskActions, tc.wantTaskActions)
			}
			if err := ValidateRecoverySignedTransfersEnvironment(); (err != nil) != tc.wantError {
				t.Fatalf("startup validation = %v, want error = %v", err, tc.wantError)
			}
		})
	}
}

func TestRecoveryTaskActionAdmissionRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, method, target string
		allowOn              bool // with QSDM_RECOVERY_TASK_ACTIONS_ENABLED=1
		allowOff             bool // without it
	}{
		{"exact task submit", "POST", "/api/v1/tasks/actions/submit-signed", true, false},
		{"query does not alias path", "POST", "/api/v1/tasks/actions/submit-signed?client=hive", true, false},
		{"signed transfer unchanged", "POST", "/api/v1/wallet/submit-signed", true, true},
		{"reads unchanged", "GET", "/api/v1/tasks/actions", true, true},
		{"preflight", "OPTIONS", "/api/v1/tasks/actions/submit-signed", true, true},
		{"stream submit stays closed", "POST", "/api/v1/streams/actions/submit-signed", false, false},
		{"stream nonce write stays closed", "POST", "/api/v1/streams/nonce", false, false},
		{"recovery capsule stays closed", "POST", "/api/v1/wallet/recovery/capsules/submit-signed", false, false},
		{"task action prefix", "POST", "/api/v1/tasks/actions/", false, false},
		{"task action list write", "POST", "/api/v1/tasks/actions", false, false},
		{"task route write", "POST", "/api/v1/tasks/qsdm-edge-worker", false, false},
		{"child alias", "POST", "/api/v1/tasks/actions/submit-signed/extra", false, false},
		{"trailing slash", "POST", "/api/v1/tasks/actions/submit-signed/", false, false},
		{"suffix alias", "POST", "/api/v1/tasks/actions/submit-signed2", false, false},
		{"encoded letter", "POST", "/api/v1/tasks/actions/submit%2Dsigned", false, false},
		{"encoded separator", "POST", "/api/v1/tasks%2Factions/submit-signed", false, false},
		{"encoded api prefix", "POST", "/%61pi/v1/tasks/actions/submit-signed", false, false},
		{"double slash", "POST", "//api/v1/tasks/actions/submit-signed", false, false},
		{"inner double slash", "POST", "/api/v1/tasks//actions/submit-signed", false, false},
		{"dot segment", "POST", "/api/v1/tasks/./actions/submit-signed", false, false},
		{"dot dot segment", "POST", "/api/v1/streams/../tasks/actions/submit-signed", false, false},
		{"encoded dot segment", "POST", "/api/v1/tasks/%2e/actions/submit-signed", false, false},
		{"put", "PUT", "/api/v1/tasks/actions/submit-signed", false, false},
		{"patch", "PATCH", "/api/v1/tasks/actions/submit-signed", false, false},
		{"delete", "DELETE", "/api/v1/tasks/actions/submit-signed", false, false},
		{"lowercase method", "post", "/api/v1/tasks/actions/submit-signed", false, false},
		{"unknown version", "POST", "/api/v2/tasks/actions/submit-signed", false, false},
		{"admin mutation", "POST", "/api/admin/produce-block", false, false},
		{"mining stays canary gated", "POST", "/api/v1/mining/submit", false, false},
	} {
		for _, enabled := range []bool{false, true} {
			want := tc.allowOff
			if enabled {
				want = tc.allowOn
			}
			name := tc.name + map[bool]string{false: "/off", true: "/on"}[enabled]
			t.Run(name, func(t *testing.T) {
				policy := followerWriteAdmission{readOnly: true, recoverySignedTransfers: true, recoveryTaskActions: enabled}
				called := false
				handler := policy.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					called = true
					w.WriteHeader(http.StatusNoContent)
				}))
				recorder := httptest.NewRecorder()
				handler.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.target, nil))
				if called != want {
					t.Fatalf("handler called = %v, want %v; status=%d body=%s", called, want, recorder.Code, recorder.Body.String())
				}
				if !want && (recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("X-QSDM-Node-Role") != "recovery-producer") {
					t.Fatalf("recovery rejection = %d, headers=%v", recorder.Code, recorder.Header())
				}
			})
		}
	}
}

func TestRecoveryTaskActionRejectsInvalidRawPath(t *testing.T) {
	policy := followerWriteAdmission{readOnly: true, recoverySignedTransfers: true, recoveryTaskActions: true}
	for _, rawPath := range []string{"/%zz", "/unrelated", "/api/v1/tasks/actions/submit%2dsigned"} {
		req := httptest.NewRequest(http.MethodPost, recoveryTaskActionPath, nil)
		req.URL.RawPath = rawPath
		called := false
		policy.middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(httptest.NewRecorder(), req)
		if isRecoveryTaskActionRequest(req) || called {
			t.Fatalf("invalid or encoded RawPath admitted: %q", rawPath)
		}
	}
}

func TestRecoveryTaskActionGateRunsBeforeMuxRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc(recoveryTaskActionPath, func(w http.ResponseWriter, r *http.Request) {
		t.Error("noncanonical request reached the task-action handler")
	})
	handler := (followerWriteAdmission{readOnly: true, recoverySignedTransfers: true, recoveryTaskActions: true}).middleware(mux)
	for _, target := range []string{"//api/v1/tasks/actions/submit-signed", "/api//v1/tasks/actions/submit-signed", "/api/v1/streams/../tasks/actions/submit-signed"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, target, nil))
		if recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("Location") != "" {
			t.Fatalf("%s normalized or redirected: status=%d location=%q", target, recorder.Code, recorder.Header().Get("Location"))
		}
	}
}

func TestRecoveryTaskActionPolicyCapturedAtServerConstruction(t *testing.T) {
	for _, initiallyEnabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "cannot enable after startup", true: "cannot disable after startup"}[initiallyEnabled], func(t *testing.T) {
			t.Setenv("QSDM_API_READ_ONLY", "1")
			t.Setenv("QSDM_NETWORK_BLOCK_PRODUCER", "1")
			t.Setenv(recoverySignedTransfersEnv, "1")
			initial, changed := "0", "1"
			if initiallyEnabled {
				initial, changed = changed, initial
			}
			t.Setenv(recoveryTaskActionsEnv, initial)
			logger := logging.NewLogger(filepath.Join(t.TempDir(), "api.log"), false)
			t.Cleanup(func() { _ = logger.Close() })
			server, err := NewServer(&config.Config{JWTHMACSecret: strings.Repeat("s", 32)}, logger, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv(recoveryTaskActionsEnv, changed)
			recorder := httptest.NewRecorder()
			handler := server.writeAdmission.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, recoveryTaskActionPath, nil))
			want := http.StatusServiceUnavailable
			if initiallyEnabled {
				want = http.StatusNoContent
			}
			if recorder.Code != want {
				t.Fatalf("changed environment altered captured policy: got %d want %d", recorder.Code, want)
			}
		})
	}
}
