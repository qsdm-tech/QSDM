package api

// response counters of the enrollment routes admitted by the
// recovery policy (QSDM_HL2_ENROLLMENT_OPEN). They count every response,
// including the handler's shape and signature refusals, which never reach
// the producer's submitter. cmd/qsdm exports them (HL2EnrollmentHTTPStats)
// only when enrollment is open.

import (
	"net/http"
	"strconv"
	"sync"
)

var hl2EnrollmentRoutes = [2]string{"enroll", "unenroll"}

// hl2EnrollmentCodes are the status codes the enroll handler and the
// middleware produce; anything else is counted as "other".
var hl2EnrollmentCodes = [...]int{http.StatusAccepted, http.StatusBadRequest, http.StatusMethodNotAllowed,
	http.StatusConflict, http.StatusUnprocessableEntity, http.StatusServiceUnavailable}

var hl2EnrollmentHTTP struct {
	mu sync.Mutex
	n  map[string]*[2]uint64 // code label -> per route
}

func hl2RecordEnrollmentHTTP(route, code int) {
	label := "other"
	for _, c := range hl2EnrollmentCodes {
		if c == code {
			label = strconv.Itoa(code)
		}
	}
	m := &hl2EnrollmentHTTP
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.n == nil {
		m.n = make(map[string]*[2]uint64)
	}
	c := m.n[label]
	if c == nil {
		c = new([2]uint64)
		m.n[label] = c
	}
	c[route]++
}

// HL2EnrollmentHTTPStats returns code label -> route ("enroll", "unenroll")
// -> responses. Every known code and "other" is present, zero included.
func HL2EnrollmentHTTPStats() map[string]map[string]uint64 {
	out := make(map[string]map[string]uint64)
	labels := []string{"other"}
	for _, c := range hl2EnrollmentCodes {
		labels = append(labels, strconv.Itoa(c))
	}
	m := &hl2EnrollmentHTTP
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range labels {
		row := make(map[string]uint64, 2)
		for i, r := range hl2EnrollmentRoutes {
			if c := m.n[l]; c != nil {
				row[r] = c[i]
			} else {
				row[r] = 0
			}
		}
		out[l] = row
	}
	return out
}

// hl2StatusRecorder captures the response status.
type hl2StatusRecorder struct {
	http.ResponseWriter
	code    int
	written bool
}

func (w *hl2StatusRecorder) WriteHeader(code int) {
	if !w.written {
		w.code, w.written = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *hl2StatusRecorder) Write(b []byte) (int, error) {
	w.written = true
	return w.ResponseWriter.Write(b)
}
