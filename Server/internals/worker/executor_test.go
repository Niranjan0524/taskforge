package worker

import (
	"context"
	"errors"
	"testing"

	storage "github.com/Niranjan0524/taskforge/server/internals/Storage"
)

// Only the cancellation lookup is required by the executor.
type cancellationStore struct {
	storage.Storage
	cancelled bool
	err       error
}

func (s cancellationStore) IsCancelled(context.Context, storage.Task) (bool, error) {
	return s.cancelled, s.err
}

func TestChecksumReturnsRealResult(t *testing.T) {
	task := storage.Task{Type: "checksum", Payload: map[string]interface{}{"text": "abc", "duration_ms": float64(0)}}
	result, err := ExecuteTask(cancellationStore{}, context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if result["sha256"] != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || result["bytes"] != 3 {
		t.Fatalf("bad checksum: %v", result)
	}
}
func TestExecutorCancellationAndFailures(t *testing.T) {
	task := storage.Task{Type: "send_email", Payload: map[string]interface{}{"duration_ms": float64(0)}}
	if _, err := ExecuteTask(cancellationStore{cancelled: true}, context.Background(), task); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := ExecuteTask(cancellationStore{err: storage.ErrLeaseLost}, context.Background(), task); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("lease: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ExecuteTask(cancellationStore{}, ctx, task); !errors.Is(err, context.Canceled) {
		t.Fatalf("context: %v", err)
	}
	result, err := ExecuteTask(cancellationStore{}, context.Background(), task)
	if err != nil || result["simulated"] != true {
		t.Fatalf("simulation: %v %v", result, err)
	}
	task.Payload["fail"] = true
	if _, err := ExecuteTask(cancellationStore{}, context.Background(), task); err == nil {
		t.Fatal("demo failure did not fail")
	}
}
