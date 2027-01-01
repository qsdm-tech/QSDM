package edgepool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A completion from one worker must leave another worker's lease alone.
func TestRefusedCompletionKeepsAnotherWorkersLease(t *testing.T) {
	coordinator, err := NewCoordinator(CoordinatorConfig{
		ID: "lab-a", Token: testToken(), StateDir: t.TempDir(), CPUUnits: 100, JobTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(coordinator.Handler())
	defer server.Close()
	ctx := context.Background()
	worker := func(id string) *Agent {
		a, err := NewAgent(AgentConfig{
			CoordinatorURL: server.URL, Token: testToken(), WorkerID: id,
			Resources: []ResourceKind{ResourceCPU}, CPUUnits: 100, HTTPClient: server.Client(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.register(ctx); err != nil {
			t.Fatal(err)
		}
		return a
	}
	owner, other := worker("worker-a"), worker("worker-b")
	job, err := owner.lease(ctx, ResourceCPU)
	if err != nil {
		t.Fatal(err)
	}
	good, err := ExecuteJob(ctx, job, "")
	if err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.WorkerID = "worker-b"
	bad.Digest = "00"
	var receipt Receipt
	for i := 0; i < 3; i++ {
		if err := other.doJSON(ctx, http.MethodPost, "/v1/jobs/complete", bad, &receipt); !coordinatorHTTPStatus(err, http.StatusUnprocessableEntity) {
			t.Fatalf("a completion for another worker's lease returned %v, want HTTP 422", err)
		}
	}
	if s := coordinator.Status(); s.ActiveLeases != 1 {
		t.Fatalf("%d active leases after the refused completions, want 1", s.ActiveLeases)
	}
	if err := owner.doJSON(ctx, http.MethodPost, "/v1/jobs/complete", good, &receipt); err != nil {
		t.Fatalf("the owner's completion: %v", err)
	}
	if receipt.WorkerID != "worker-a" {
		t.Fatalf("receipt for %q", receipt.WorkerID)
	}

	// A wrong result for one's own lease still ends that lease.
	job, err = owner.lease(ctx, ResourceCPU)
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := ExecuteJob(ctx, job, "")
	if err != nil {
		t.Fatal(err)
	}
	wrong.Digest = "00"
	if err := owner.doJSON(ctx, http.MethodPost, "/v1/jobs/complete", wrong, &receipt); !coordinatorHTTPStatus(err, http.StatusUnprocessableEntity) {
		t.Fatalf("a wrong result returned %v, want HTTP 422", err)
	}
	if s := coordinator.Status(); s.ActiveLeases != 0 {
		t.Fatalf("%d active leases after the owner's own wrong result, want 0", s.ActiveLeases)
	}
}
