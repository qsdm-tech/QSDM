package chain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

func taTx(id, sender, task, action string, amount float64, payload string, nonce uint64) *mempool.Tx {
	raw, _ := json.Marshal(TaskAction{ID: id, Sender: sender, TaskID: task, Action: action, Amount: amount, Payload: payload, Nonce: nonce, Timestamp: "2026-12-26T00:00:00Z"})
	return &mempool.Tx{ID: id, Sender: sender, Nonce: nonce, ContractID: TaskContractID, Payload: raw}
}

func taProducer(s *TaskStateStore) (*BlockProducer, *mempool.Mempool) {
	bp := &BlockProducer{}
	bp.SetTaskAdmissionView(s)
	pool := mempool.New(mempool.DefaultConfig())
	pool.SetAdmissionChecker(bp.EdgeRelayOnlyAdmission(nil))
	return bp, pool
}

// Every action that creates a record for a task the chain does not hold is
// refused at submission; the consensus path is unchanged.
func TestTaskAdmission_UnknownTask(t *testing.T) {
	sender := strings.Repeat("d", 64)
	store := NewTaskStateStore()
	if err := store.ApplyAction(testCatalogAction(t, "reg", TaskActionCatalogRegister, "held-task", strings.Repeat("a", 64), 1, 1)); err != nil {
		t.Fatal(err)
	}
	_, pool := taProducer(store)
	submit := `{"round":1,"slot":1,"submission_value":"x"}`
	for i, c := range []struct {
		action, payload string
		amount          float64
	}{{"start", "", 0}, {"stop", "", 0}, {"stake", "", 1}, {"fund", "", 1}, {"unstake", "", 1}, {"withdraw", "", 1}, {"submit", submit, 0}, {"claim", "", 0}, {"migrate", `{"migrated_to":"x"}`, 0}} {
		for _, id := range []string{"junk", "Held-Task", "qsdm-system-other"} {
			if err := pool.Add(taTx(fmt.Sprint("u", i, id), sender, id, c.action, c.amount, c.payload, uint64(1000+i))); !errors.Is(err, ErrTaskUnknown) {
				t.Errorf("%s on unknown %q: %v, want ErrTaskUnknown", c.action, id, err)
			}
		}
		for j, id := range []string{"held-task", "qsdm-mother-hive", "qsdm-system-miner", "qsdm-system-pool-miner", "qsdm-hive-local-task"} {
			if err := pool.Add(taTx(fmt.Sprint("k", i, id), sender, id, c.action, c.amount, c.payload, uint64(10*i+j))); err != nil {
				t.Errorf("%s on %q refused: %v", c.action, id, err)
			}
		}
	}
	// A block that holds such an action stays valid.
	accts := NewAccountStore()
	accts.Credit(sender, 1)
	if err := store.ApplyEconomicTxAtHeight(taTx("old", sender, "junk", "stop", 0, "", 0), accts, 1_460_000); err != nil {
		t.Fatalf("the consensus path changed: %v", err)
	}
}

func TestTaskAdmission_RegistrationsPerWallet(t *testing.T) {
	who := strings.Repeat("b", 64)
	store := NewTaskStateStore()
	_, pool := taProducer(store)
	register := func(sender, task string, nonce uint64) *mempool.Tx {
		a := testCatalogAction(t, "r-"+task, TaskActionCatalogRegister, task, sender, nonce, 1)
		return taTx(a.ID, sender, task, a.Action, 0, a.Payload, nonce)
	}
	for i := 0; i < TaskCatalogMaxPerManager; i++ {
		id := fmt.Sprintf("mine-%d", i)
		if err := pool.Add(register(who, id, uint64(i+1))); err != nil {
			t.Fatalf("registration %d refused: %v", i+1, err)
		}
		if err := store.ApplyAction(testCatalogAction(t, "r-"+id, TaskActionCatalogRegister, id, who, uint64(i+1), 1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.Add(register(who, "one-more", 100)); !errors.Is(err, ErrTaskManagerFull) {
		t.Fatalf("registration above the limit: %v", err)
	}
	if err := pool.Add(register(strings.ToUpper(who), "one-more-upper", 100)); !errors.Is(err, ErrTaskManagerFull) {
		t.Fatalf("registration above the limit, sender in capitals: %v", err)
	}
	if err := pool.Add(taTx("pause", who, "mine-3", TaskActionCatalogPause, 0, "", 101)); err != nil {
		t.Fatalf("a full wallet must still manage its tasks: %v", err)
	}
	if err := pool.Add(register(strings.Repeat("c", 64), "theirs", 1)); err != nil {
		t.Fatalf("another wallet: %v", err)
	}
	for i := 0; i < TaskCatalogMaxPerManager; i++ {
		id := fmt.Sprintf("first-party-%d", i)
		if err := store.ApplyAction(testCatalogAction(t, "f-"+id, TaskActionCatalogRegister, id, TaskCatalogReservedManager, uint64(i+1), 1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.Add(register(TaskCatalogReservedManager, "first-party-more", 100)); err != nil {
		t.Fatalf("the project's own task wallet has no limit: %v", err)
	}
}

func TestTaskAdmission_WithoutAStoreRefusesNothing(t *testing.T) {
	bp := &BlockProducer{}
	tx := taTx("a", strings.Repeat("d", 64), "junk", "stop", 0, "", 0)
	if err := bp.CheckEdgeRelayOnlyAdmission(tx); err != nil {
		t.Fatal(err)
	}
	bp.SetTaskAdmissionView(NewTaskStateStore())
	if err := bp.CheckEdgeRelayOnlyAdmission(tx); !errors.Is(err, ErrTaskUnknown) {
		t.Fatal(err)
	}
	bp.SetTaskAdmissionView(nil)
	if err := bp.CheckEdgeRelayOnlyAdmission(tx); err != nil {
		t.Fatal(err)
	}
}
