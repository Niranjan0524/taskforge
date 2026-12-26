//go:build integration

package redisStore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	storage "github.com/Niranjan0524/taskforge/server/internals/Storage"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Start a disposable Redis process; never connect to or clear a user's database.
// CI installs redis-server. Set TASKFORGE_REDIS_BIN to a custom local binary.
func testStore(t *testing.T) (*redisStruct, context.Context) {
	t.Helper()
	binary := os.Getenv("TASKFORGE_REDIS_BIN")
	if binary == "" {
		var err error
		binary, err = exec.LookPath("redis-server")
		if err != nil {
			t.Fatal("redis-server not installed; install Redis to run integration tests")
		}
	}
	dir, err := os.MkdirTemp("", "tf-redis-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "redis.sock")
	cmd := exec.Command(binary, "--port", "0", "--unixsocket", socket, "--unixsocketperm", "700", "--save", "", "--appendonly", "no", "--dir", dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, DialTimeout: 100 * time.Millisecond, MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	t.Cleanup(cancel)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if client.Ping(ctx).Err() == nil {
			return NewRedisStore(client), ctx
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("disposable Redis did not become ready")
	return nil, nil
}

func create(t *testing.T, store *redisStruct, ctx context.Context, priority, maxRetries int) storage.Task {
	t.Helper()
	task := storage.Task{ID: uuid.NewString(), Type: "custom", Payload: map[string]interface{}{"empty": map[string]interface{}{}, "list": []interface{}{}}, Priority: priority, MaxRetries: maxRetries}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	return task
}

func claim(t *testing.T, store *redisStruct, ctx context.Context) storage.Task {
	t.Helper()
	task, err := store.PopTask(ctx)
	if err != nil || task.ID == "" {
		t.Fatalf("claim: %+v %v", task, err)
	}
	return task
}

func get(t *testing.T, store *redisStruct, ctx context.Context, id string) storage.Task {
	t.Helper()
	err, task := store.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func eventuallyClaim(t *testing.T, store *redisStruct, ctx context.Context) storage.Task {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		task, err := store.PopTask(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if task.ID != "" {
			return task
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("delayed retry never became claimable")
	return storage.Task{}
}

func TestAtomicPriorityAndCompletion(t *testing.T) {
	store, ctx := testStore(t)
	low := create(t, store, ctx, 1, 0)
	high := create(t, store, ctx, 9, 0)
	first := claim(t, store, ctx)
	if first.ID != high.ID || first.Status != "running" || first.LeaseToken == "" || first.StartedAt == nil {
		t.Fatalf("invalid high-priority claim: %+v", first)
	}
	if !strings.Contains(string(mustJSON(t, first)), `"empty":{}`) {
		t.Fatal("payload object shape changed")
	}
	if strings.Contains(string(mustJSON(t, first)), first.LeaseToken) {
		t.Fatal("lease token leaked")
	}
	if err := store.MarkTaskCompleted(ctx, first, map[string]interface{}{"ok": true}); err != nil {
		t.Fatal(err)
	}
	finished := get(t, store, ctx, high.ID)
	if finished.Status != "completed" || finished.CompletedAt == nil || finished.Result["ok"] != true {
		t.Fatalf("completion not persisted: %+v", finished)
	}
	if next := claim(t, store, ctx); next.ID != low.ID {
		t.Fatal("wrong next task")
	}
	if _, err := store.Client.ZScore(ctx, processingQueue, high.ID).Result(); !errors.Is(err, redis.Nil) {
		t.Fatal("completed task still processing")
	}
}

func mustJSON(t *testing.T, task storage.Task) []byte {
	t.Helper()
	b, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestConcurrentWorkersClaimOnce(t *testing.T) {
	store, ctx := testStore(t)
	const count = 24
	for i := 0; i < count; i++ {
		create(t, store, ctx, i%10, 0)
	}
	var wg sync.WaitGroup
	claimed := make(chan string, count)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				task, err := store.PopTask(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				if task.ID == "" {
					return
				}
				claimed <- task.ID
				if err := store.MarkTaskCompleted(ctx, task, nil); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(claimed)
	seen := map[string]bool{}
	for id := range claimed {
		if seen[id] {
			t.Fatalf("duplicate claim %s", id)
		}
		seen[id] = true
	}
	if len(seen) != count {
		t.Fatalf("claimed %d of %d tasks", len(seen), count)
	}
}

func TestRetryBackoffAndDeadLetter(t *testing.T) {
	store, ctx := testStore(t)
	task := create(t, store, ctx, 5, 1)
	first := claim(t, store, ctx)
	if err := store.RetryTask(ctx, first, "temporary failure"); err != nil {
		t.Fatal(err)
	}
	pending := get(t, store, ctx, task.ID)
	if pending.Status != "pending" || pending.RetryCount != 1 || pending.NextAttemptAt == nil || pending.LastError != "temporary failure" {
		t.Fatalf("retry state %+v", pending)
	}
	early, err := store.PopTask(ctx)
	if err != nil || early.ID != "" {
		t.Fatalf("retry became ready early: %+v %v", early, err)
	}
	second := eventuallyClaim(t, store, ctx)
	if second.ID != first.ID || second.LeaseToken == first.LeaseToken {
		t.Fatal("retry did not receive a fresh fencing token")
	}
	if err := store.RetryTask(ctx, second, "permanent failure"); err != nil {
		t.Fatal(err)
	}
	dead := get(t, store, ctx, task.ID)
	if dead.Status != "dead" || dead.RetryCount != 1 || dead.CompletedAt == nil || dead.LastError != "permanent failure" {
		t.Fatalf("dead state %+v", dead)
	}
	if _, err := store.Client.ZScore(ctx, deadQueue, task.ID).Result(); err != nil {
		t.Fatal("dead letter missing", err)
	}
}

func TestExpiredLeaseRecoveryAndStaleWorkerFencing(t *testing.T) {
	store, ctx := testStore(t)
	task := create(t, store, ctx, 1, 1)
	first := claim(t, store, ctx)
	if err := store.RenewTaskLease(ctx, first); err != nil {
		t.Fatal(err)
	}
	if recovered, err := store.RecoverStaleTask(ctx, task.ID); err != nil || recovered {
		t.Fatalf("active lease reclaimed: %v %v", recovered, err)
	}
	// Simulate a worker disappearing without waiting thirty seconds.
	if err := store.Client.ZAdd(ctx, processingQueue, redis.Z{Score: 0, Member: task.ID}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTaskCompleted(ctx, first, nil); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("expired worker completed task: %v", err)
	}
	stale, err := store.GetStaleTasks(ctx)
	if err != nil || len(stale) != 1 || stale[0] != task.ID {
		t.Fatalf("stale scan %v %v", stale, err)
	}
	if recovered, err := store.RecoverStaleTask(ctx, task.ID); err != nil || !recovered {
		t.Fatalf("recovery %v %v", recovered, err)
	}
	if recovered, err := store.RecoverStaleTask(ctx, task.ID); err != nil || recovered {
		t.Fatalf("duplicate recovery %v %v", recovered, err)
	}
	second := eventuallyClaim(t, store, ctx)
	if err := store.RenewTaskLease(ctx, first); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("old token renewed: %v", err)
	}
	if err := store.MarkTaskCompleted(ctx, first, nil); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("old token completed: %v", err)
	}
	if err := store.MarkTaskCompleted(ctx, second, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCancellationDeletionAndZeroRetries(t *testing.T) {
	store, ctx := testStore(t)
	pending := create(t, store, ctx, 1, 0)
	if err := store.CancelTask(ctx, pending.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.CancelTask(ctx, pending.ID); err != nil {
		t.Fatal("cancel should be idempotent", err)
	}
	if task, err := store.PopTask(ctx); err != nil || task.ID != "" {
		t.Fatalf("cancelled task claimed: %+v %v", task, err)
	}
	running := create(t, store, ctx, 1, 0)
	owner := claim(t, store, ctx)
	if err := store.DeleteTask(ctx, running.ID); !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("running delete: %v", err)
	}
	if err := store.CancelTask(ctx, running.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTaskCompleted(ctx, owner, nil); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("cancelled task overwritten: %v", err)
	}
	if err := store.DeleteTask(ctx, running.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := readTask(ctx, store.Client, running.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("deleted key remains: %v", err)
	}
	dead := create(t, store, ctx, 1, 0)
	if err := store.RetryTask(ctx, claim(t, store, ctx), "no retry"); err != nil {
		t.Fatal(err)
	}
	if task := get(t, store, ctx, dead.ID); task.Status != "dead" || task.RetryCount != 0 {
		t.Fatalf("zero retries: %+v", task)
	}
}
