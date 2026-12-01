package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

var traceUpgrader = websocket.Upgrader{
	HandshakeTimeout: 5 * time.Second,
	ReadBufferSize:   1024,
	WriteBufferSize:  4096,
}

const (
	traceStreamLimit  = 32
	traceWriteTimeout = 5 * time.Second
	tracePingInterval = 25 * time.Second
	tracePongTimeout  = 45 * time.Second
)

var traceStreams = make(chan struct{}, traceStreamLimit)

// RecentListMaxLimit caps ?n= on the recent-record lists: contract traces
// (/api/v1/contracts/traces, /api/v1/contracts/traces/ws, /api/admin/traces)
// and receipts (/api/admin/receipts). Same idea as MiningReceiptsListMaxLimit:
// a client may ask for any n, one call returns at most this many records.
const RecentListMaxLimit = 1000

// ListContractTraces returns recent traces or traces filtered by contract+function.
func (h *Handlers) ListContractTraces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErrorResponse(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.contractEngine == nil || h.contractEngine.Tracer() == nil {
		writeErrorResponse(w, http.StatusServiceUnavailable, "contract tracer not available")
		return
	}
	tr := h.contractEngine.Tracer()
	contractID := strings.TrimSpace(r.URL.Query().Get("contract"))
	function := strings.TrimSpace(r.URL.Query().Get("function"))
	if contractID != "" && function != "" {
		writeJSONResponse(w, http.StatusOK, map[string]interface{}{
			"traces": tr.GetByCall(contractID, function),
			"count":  len(tr.GetByCall(contractID, function)),
		})
		return
	}
	n := 20
	if s := r.URL.Query().Get("n"); s != "" {
		if p, err := strconv.Atoi(s); err == nil && p > 0 {
			n = p
		}
	}
	if n > RecentListMaxLimit {
		n = RecentListMaxLimit
	}
	recent := tr.Recent(n)
	writeJSONResponse(w, http.StatusOK, map[string]interface{}{"traces": recent, "count": len(recent)})
}

// GetContractTrace gets a specific trace by ID.
func (h *Handlers) GetContractTrace(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErrorResponse(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.contractEngine == nil || h.contractEngine.Tracer() == nil {
		writeErrorResponse(w, http.StatusServiceUnavailable, "contract tracer not available")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/contracts/trace/")
	if id == "" {
		writeErrorResponse(w, http.StatusBadRequest, "trace id required")
		return
	}
	tr, ok := h.contractEngine.Tracer().Get(id)
	if !ok {
		writeErrorResponse(w, http.StatusNotFound, "trace not found")
		return
	}
	writeJSONResponse(w, http.StatusOK, tr)
}

// ContractTraceStats returns aggregate trace stats.
func (h *Handlers) ContractTraceStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErrorResponse(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.contractEngine == nil || h.contractEngine.Tracer() == nil {
		writeErrorResponse(w, http.StatusServiceUnavailable, "contract tracer not available")
		return
	}
	writeJSONResponse(w, http.StatusOK, h.contractEngine.Tracer().Stats())
}

// StreamContractTracesWS streams recent traces over websocket for dashboard/dev tools.
func (h *Handlers) StreamContractTracesWS(w http.ResponseWriter, r *http.Request) {
	if h.contractEngine == nil || h.contractEngine.Tracer() == nil {
		writeErrorResponse(w, http.StatusServiceUnavailable, "contract tracer not available")
		return
	}
	select {
	case traceStreams <- struct{}{}:
		defer func() { <-traceStreams }()
	default:
		writeErrorResponse(w, http.StatusTooManyRequests, "too many contract trace streams")
		return
	}

	// Keep Gorilla's same-host origin policy for direct and CLI requests.
	// Allow a cross-origin browser only if the CORS middleware matched its
	// exact origin. A wildcard CORS policy never opens the stream.
	upgrader := traceUpgrader
	origin := r.Header.Get("Origin")
	if origin != "" && origin != "*" && origin != "null" && w.Header().Get("Access-Control-Allow-Origin") == origin {
		upgrader.CheckOrigin = func(req *http.Request) bool { return req.Header.Get("Origin") == origin }
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	// Read control frames so close and pong are handled. The stream is
	// server-to-client only, so any application message ends the stream.
	conn.SetReadLimit(4096)
	if err := conn.SetReadDeadline(time.Now().Add(tracePongTimeout)); err != nil {
		return
	}
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(tracePongTimeout))
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = conn.NextReader()
	}()

	n := 10
	if s := r.URL.Query().Get("n"); s != "" {
		if p, err := strconv.Atoi(s); err == nil && p > 0 {
			n = p
		}
	}
	if n > RecentListMaxLimit {
		n = RecentListMaxLimit
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	pings := time.NewTicker(tracePingInterval)
	defer pings.Stop()

	writeTrace := func() error {
		if err := conn.SetWriteDeadline(time.Now().Add(traceWriteTimeout)); err != nil {
			return err
		}
		return conn.WriteJSON(map[string]interface{}{
			"type":      "contract_traces",
			"timestamp": time.Now().UTC(),
			"traces":    h.contractEngine.Tracer().Recent(n),
		})
	}
	if err := writeTrace(); err != nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			return
		case <-pings.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(traceWriteTimeout)); err != nil {
				return
			}
		case <-ticker.C:
			if err := writeTrace(); err != nil {
				return
			}
		}
	}
}
