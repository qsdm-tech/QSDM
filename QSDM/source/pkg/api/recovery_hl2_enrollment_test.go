package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHL2EnrollmentOpenEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, open, transfers string
		want, wantError       bool
	}{
		{"default off", "", "1", false, false},
		{"explicit off", "0", "1", false, false},
		{"numeric on", "1", "1", true, false},
		{"boolean on", "true", "true", true, false},
		{"reject yes", "yes", "1", false, true},
		{"reject garbage", "2", "1", false, true},
		{"requires recovery mode", "1", "", false, true},
		{"requires recovery mode explicit off", "1", "0", false, true},
		{"off without recovery mode is fine", "0", "", false, false},
		{"unset without recovery mode is fine", "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(HL2EnrollmentOpenEnv, tc.open)
			t.Setenv(recoveryTaskActionsEnv, "")
			t.Setenv(recoverySignedTransfersEnv, tc.transfers)
			t.Setenv("QSDM_API_READ_ONLY", "1")
			t.Setenv("QSDM_NETWORK_BLOCK_PRODUCER", "1")
			got, err := HL2EnrollmentOpen()
			if (err != nil) != tc.wantError || got != tc.want {
				t.Fatalf("HL2EnrollmentOpen = %v, %v; want %v, error %v", got, err, tc.want, tc.wantError)
			}
			if err := ValidateRecoverySignedTransfersEnvironment(); (err != nil) != tc.wantError {
				t.Fatalf("startup validation = %v, want error = %v", err, tc.wantError)
			}
		})
	}
}

func TestHL2EnrollmentAdmissionRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, method, target string
		allowOn, allowOff    bool
	}{
		{"enroll", "POST", "/api/v1/mining/enroll", true, false},
		{"unenroll", "POST", "/api/v1/mining/unenroll", true, false},
		{"query does not alias path", "POST", "/api/v1/mining/enroll?x=1", true, false},
		{"signed transfer unchanged", "POST", "/api/v1/wallet/submit-signed", true, true},
		{"enrollment read unchanged", "GET", "/api/v1/mining/enrollment/node-1", true, true},
		{"mining submit stays canary gated", "POST", "/api/v1/mining/submit", false, false},
		{"slash stays closed", "POST", "/api/v1/mining/slash", false, false},
		{"task actions stay closed", "POST", "/api/v1/tasks/actions/submit-signed", false, false},
		{"trailing slash", "POST", "/api/v1/mining/enroll/", false, false},
		{"suffix alias", "POST", "/api/v1/mining/enrollx", false, false},
		{"child alias", "POST", "/api/v1/mining/unenroll/extra", false, false},
		{"encoded letter", "POST", "/api/v1/mining/%65nroll", false, false},
		{"encoded separator", "POST", "/api/v1/mining%2Fenroll", false, false},
		{"double slash", "POST", "//api/v1/mining/enroll", false, false},
		{"dot segment", "POST", "/api/v1/mining/./enroll", false, false},
		{"dot dot segment", "POST", "/api/v1/tasks/../mining/enroll", false, false},
		{"put", "PUT", "/api/v1/mining/enroll", false, false},
		{"lowercase method", "post", "/api/v1/mining/unenroll", false, false},
	} {
		for _, enabled := range []bool{false, true} {
			want := tc.allowOff
			if enabled {
				want = tc.allowOn
			}
			t.Run(tc.name+map[bool]string{false: "/off", true: "/on"}[enabled], func(t *testing.T) {
				policy := followerWriteAdmission{readOnly: true, recoverySignedTransfers: true, hl2Enrollment: enabled}
				called := false
				handler := policy.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					called = true
					w.WriteHeader(http.StatusAccepted)
				}))
				recorder := httptest.NewRecorder()
				handler.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.target, nil))
				if called != want {
					t.Fatalf("handler called = %v, want %v; status=%d", called, want, recorder.Code)
				}
				if !want && (recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("X-QSDM-Node-Role") != "recovery-producer") {
					t.Fatalf("recovery rejection = %d, headers=%v", recorder.Code, recorder.Header())
				}
			})
		}
	}
	// The read-only follower policy (no recovery) never admits the routes.
	follower := followerWriteAdmission{readOnly: true, hl2Enrollment: true}
	rec := httptest.NewRecorder()
	follower.middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("follower admitted enroll") })).
		ServeHTTP(rec, httptest.NewRequest(http.MethodPost, hl2EnrollPath, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("follower status %d", rec.Code)
	}
}

func TestHL2EnrollmentHTTPStats(t *testing.T) {
	before := HL2EnrollmentHTTPStats()
	policy := followerWriteAdmission{readOnly: true, recoverySignedTransfers: true, hl2Enrollment: true}
	for _, c := range []struct {
		path string
		code int
	}{{hl2EnrollPath, http.StatusAccepted}, {hl2EnrollPath, http.StatusUnprocessableEntity}, {hl2UnenrollPath, http.StatusBadRequest}, {hl2UnenrollPath, http.StatusTeapot}, {hl2UnenrollPath, 0}} {
		code := c.code
		h := policy.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if code == 0 {
				_, _ = w.Write([]byte("implicit 200"))
				return
			}
			w.WriteHeader(code)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, c.path, nil))
	}
	after := HL2EnrollmentHTTPStats()
	diff := func(code, route string) uint64 { return after[code][route] - before[code][route] }
	if diff("202", "enroll") != 1 || diff("422", "enroll") != 1 || diff("400", "unenroll") != 1 || diff("other", "unenroll") != 2 || diff("202", "unenroll") != 0 {
		t.Fatalf("stats before %v after %v", before, after)
	}
	if len(after) != 7 {
		t.Fatalf("code labels %v", after)
	}
}
