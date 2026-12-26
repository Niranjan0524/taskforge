package redisStore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	storage "github.com/Niranjan0524/taskforge/server/internals/Storage"
	"github.com/Niranjan0524/taskforge/server/internals/handlers/webSockets"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	readyQueue      = "queue:priority"
	delayedQueue    = "queue:delayed"
	processingQueue = "tasks:processing"
	deadQueue       = "queue:dead"
)

var terminalStatuses = []string{"pending", "completed", "failed", "cancelled"}

type redisStruct struct {
	Client *redis.Client
}

func NewRedisStore(client *redis.Client) *redisStruct {
	return &redisStruct{Client: client}
}

func redisTaskKey(id string) string { return "task:" + id }
func leaseKey(id string) string     { return "lease:" + id }

func validID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil && !strings.Contains(id, ":")
}

func priorityScore(priority int, now time.Time) float64 {
	return float64(priority)*1e13 - float64(now.UnixMilli())
}

// Redis TIME gives all workers the same clock for lease expiry and retry eligibility.
func redisNow(ctx context.Context, cmd redis.Cmdable) (time.Time, error) {
	now, err := cmd.Time(ctx).Result()
	return now.UTC(), err
}

func readTask(ctx context.Context, cmd redis.Cmdable, id string) (storage.Task, error) {
	if !validID(id) {
		return storage.Task{}, storage.ErrNotFound
	}
	raw, err := cmd.Get(ctx, redisTaskKey(id)).Result()
	if errors.Is(err, redis.Nil) {
		return storage.Task{}, storage.ErrNotFound
	}
	if err != nil {
		return storage.Task{}, err
	}
	var task storage.Task
	err = json.Unmarshal([]byte(raw), &task)
	return task, err
}

// Retry optimistic transactions if a competing worker changes a watched key.
// Never perform an external side effect from inside a WATCH callback.
func (r *redisStruct) watch(ctx context.Context, fn func(*redis.Tx) error, keys ...string) error {
	for i := 0; i < 40; i++ {
		err := r.Client.Watch(ctx, fn, keys...)
		if !errors.Is(err, redis.TxFailedErr) {
			return err
		}
		timer := time.NewTimer(time.Duration(1+rand.Intn(5)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("redis transaction contention: %w", redis.TxFailedErr)
}

// All lifecycle changes update the task, indices and event in the same
// transaction. Redis pub/sub is transient; the REST snapshot is authoritative.
func clearIndices(ctx context.Context, pipe redis.Pipeliner, id string) {
	pipe.ZRem(ctx, readyQueue, id)
	pipe.ZRem(ctx, delayedQueue, id)
	pipe.ZRem(ctx, processingQueue, id)
	pipe.ZRem(ctx, deadQueue, id)
	for _, status := range terminalStatuses {
		pipe.SRem(ctx, "tasks:"+status, id)
	}
}

func saveTransition(ctx context.Context, tx *redis.Tx, task storage.Task, now time.Time, token string) error {
	data, err := json.Marshal(task)
	if err != nil {
		return err
	}
	event, err := webSockets.MarshalTaskStatus(task.ID, task)
	if err != nil {
		return err
	}
	_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		clearIndices(ctx, pipe, task.ID)
		pipe.Set(ctx, redisTaskKey(task.ID), data, 0)
		pipe.Del(ctx, leaseKey(task.ID))
		switch task.Status {
		case "pending":
			pipe.SAdd(ctx, "tasks:pending", task.ID)
			if task.NextAttemptAt != nil {
				pipe.ZAdd(ctx, delayedQueue, redis.Z{Score: float64(task.NextAttemptAt.UnixMilli()), Member: task.ID})
			} else {
				pipe.ZAdd(ctx, readyQueue, redis.Z{Score: priorityScore(task.Priority, now), Member: task.ID})
			}
		case "running":
			pipe.Set(ctx, leaseKey(task.ID), token, 0)
			pipe.ZAdd(ctx, processingQueue, redis.Z{Score: float64(now.Add(storage.LeaseDuration).UnixMilli()), Member: task.ID})
		case "dead":
			pipe.ZAdd(ctx, deadQueue, redis.Z{Score: float64(now.UnixMilli()), Member: task.ID})
		default:
			pipe.SAdd(ctx, "tasks:"+task.Status, task.ID)
		}
		pipe.Publish(ctx, webSockets.TaskStatusChannel, event)
		return nil
	})
	return err
}

func (r *redisStruct) CreateTask(ctx context.Context, task storage.Task) error {
	if !validID(task.ID) || task.Priority < 0 || task.Priority > 10 || task.MaxRetries < 0 || task.MaxRetries > 10 {
		return storage.ErrConflict
	}
	return r.watch(ctx, func(tx *redis.Tx) error {
		if _, err := readTask(ctx, tx, task.ID); err == nil {
			return storage.ErrConflict
		} else if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		now, err := redisNow(ctx, tx)
		if err != nil {
			return err
		}
		task.Status = "pending"
		task.CreatedAt = now
		task.RetryCount = 0
		task.StartedAt = nil
		task.CompletedAt = nil
		task.NextAttemptAt = nil
		task.Result = nil
		task.LastError = ""
		return saveTransition(ctx, tx, task, now, "")
	}, redisTaskKey(task.ID), leaseKey(task.ID))
}

func (r *redisStruct) GetTask(ctx context.Context, id string) (error, storage.Task) {
	task, err := readTask(ctx, r.Client, id)
	return err, task
}

func (r *redisStruct) GetTaskStatus(ctx context.Context, id string) (string, error) {
	task, err := readTask(ctx, r.Client, id)
	return task.Status, err
}

func (r *redisStruct) GetAllTasks(ctx context.Context) ([]storage.Task, error) {
	tasks := make([]storage.Task, 0)
	seen := make(map[string]bool)
	var cursor uint64
	for {
		keys, next, err := r.Client.Scan(ctx, cursor, "task:*", 100).Result()
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			id := strings.TrimPrefix(key, "task:")
			if seen[id] {
				continue
			}
			seen[id] = true
			task, err := readTask(ctx, r.Client, id)
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			tasks = append(tasks, task)
		}
		if next == 0 {
			return tasks, nil
		}
		cursor = next
	}
}

func (r *redisStruct) DeleteTask(ctx context.Context, id string) error {
	if !validID(id) {
		return storage.ErrNotFound
	}
	return r.watch(ctx, func(tx *redis.Tx) error {
		task, err := readTask(ctx, tx, id)
		if err != nil {
			return err
		}
		// A running task must be cancelled first so a stale worker cannot
		// silently continue against a deleted record.
		if task.Status == "running" {
			return storage.ErrConflict
		}
		event, err := json.Marshal(map[string]interface{}{"type": "taskDeleted", "data": map[string]string{"taskId": id}})
		if err != nil {
			return err
		}
		_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			clearIndices(ctx, pipe, id)
			pipe.Del(ctx, redisTaskKey(id), leaseKey(id))
			pipe.Publish(ctx, webSockets.TaskStatusChannel, event)
			return nil
		})
		return err
	}, redisTaskKey(id), leaseKey(id))
}

func (r *redisStruct) promoteDueTasks(ctx context.Context) error {
	now, err := redisNow(ctx, r.Client)
	if err != nil {
		return err
	}
	ids, err := r.Client.ZRangeByScore(ctx, delayedQueue, &redis.ZRangeBy{Min: "-inf", Max: fmt.Sprint(now.UnixMilli()), Count: 100}).Result()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := r.watch(ctx, func(tx *redis.Tx) error {
			t, err := readTask(ctx, tx, id)
			if errors.Is(err, storage.ErrNotFound) || (err == nil && (t.Status != "pending" || t.NextAttemptAt == nil)) {
				_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error { pipe.ZRem(ctx, delayedQueue, id); return nil })
				return err
			}
			if err != nil {
				return err
			}
			now, err := redisNow(ctx, tx)
			if err != nil {
				return err
			}
			if t.NextAttemptAt.After(now) {
				return nil
			}
			t.NextAttemptAt = nil
			return saveTransition(ctx, tx, t, now, "")
		}, redisTaskKey(id), leaseKey(id)); err != nil {
			return err
		}
	}
	return nil
}

// PopTask is a claim, not a destructive pop. WATCH the task, lease and
// priority index; transition to running in one atomic EXEC.
func (r *redisStruct) PopTask(ctx context.Context) (storage.Task, error) {
	if err := r.promoteDueTasks(ctx); err != nil {
		return storage.Task{}, err
	}
	for i := 0; i < 100; i++ {
		ids, err := r.Client.ZRevRange(ctx, readyQueue, 0, 0).Result()
		if err != nil || len(ids) == 0 {
			return storage.Task{}, err
		}
		id := ids[0]
		var claimed storage.Task
		err = r.watch(ctx, func(tx *redis.Tx) error {
			claimed = storage.Task{}
			current, err := tx.ZRevRange(ctx, readyQueue, 0, 0).Result()
			if err != nil {
				return err
			}
			if len(current) == 0 || current[0] != id {
				return nil
			}
			task, err := readTask(ctx, tx, id)
			if errors.Is(err, storage.ErrNotFound) || (err == nil && (task.Status != "pending" || task.NextAttemptAt != nil)) {
				_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error { pipe.ZRem(ctx, readyQueue, id); return nil })
				return err
			}
			if err != nil {
				return err
			}
			now, err := redisNow(ctx, tx)
			if err != nil {
				return err
			}
			task.Status = "running"
			task.StartedAt = &now
			task.CompletedAt = nil
			task.LeaseToken = uuid.NewString()
			if err := saveTransition(ctx, tx, task, now, task.LeaseToken); err != nil {
				return err
			}
			claimed = task
			return nil
		}, readyQueue, redisTaskKey(id), leaseKey(id))
		if err != nil {
			return storage.Task{}, err
		}
		if claimed.ID != "" {
			return claimed, nil
		}
	}
	return storage.Task{}, nil
}

func checkLease(ctx context.Context, tx *redis.Tx, task storage.Task, token string, now time.Time) error {
	if task.Status != "running" || token == "" {
		return storage.ErrLeaseLost
	}
	current, err := tx.Get(ctx, leaseKey(task.ID)).Result()
	if errors.Is(err, redis.Nil) {
		return storage.ErrLeaseLost
	}
	if err != nil {
		return err
	}
	if current != token {
		return storage.ErrLeaseLost
	}
	expiry, err := tx.ZScore(ctx, processingQueue, task.ID).Result()
	if errors.Is(err, redis.Nil) {
		return storage.ErrLeaseLost
	}
	if err != nil {
		return err
	}
	if expiry <= float64(now.UnixMilli()) {
		return storage.ErrLeaseLost
	}
	return nil
}

func (r *redisStruct) withLease(ctx context.Context, claim storage.Task, action func(*redis.Tx, storage.Task, time.Time) error) error {
	if !validID(claim.ID) {
		return storage.ErrLeaseLost
	}
	return r.watch(ctx, func(tx *redis.Tx) error {
		t, err := readTask(ctx, tx, claim.ID)
		if errors.Is(err, storage.ErrNotFound) {
			return storage.ErrLeaseLost
		}
		if err != nil {
			return err
		}
		now, err := redisNow(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkLease(ctx, tx, t, claim.LeaseToken, now); err != nil {
			return err
		}
		return action(tx, t, now)
	}, redisTaskKey(claim.ID), leaseKey(claim.ID))
}

func (r *redisStruct) RenewTaskLease(ctx context.Context, claim storage.Task) error {
	return r.withLease(ctx, claim, func(tx *redis.Tx, t storage.Task, now time.Time) error {
		_, err := tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			// Rewriting the lease key invalidates any concurrent WATCH by recovery.
			pipe.Set(ctx, leaseKey(t.ID), claim.LeaseToken, 0)
			pipe.ZAdd(ctx, processingQueue, redis.Z{Score: float64(now.Add(storage.LeaseDuration).UnixMilli()), Member: t.ID})
			return nil
		})
		return err
	})
}

func (r *redisStruct) MarkTaskCompleted(ctx context.Context, claim storage.Task, result map[string]interface{}) error {
	return r.withLease(ctx, claim, func(tx *redis.Tx, t storage.Task, now time.Time) error {
		t.Status = "completed"
		t.CompletedAt = &now
		t.LastError = ""
		t.Result = result
		return saveTransition(ctx, tx, t, now, "")
	})
}

// Cap exponential backoff at 16s, with small jitter, to avoid retry storms.
func retryDelay(retry int) time.Duration {
	seconds := 1 << min(retry-1, 4)
	return time.Duration(seconds)*time.Second + time.Duration(rand.Intn(250))*time.Millisecond
}

func failAttempt(ctx context.Context, tx *redis.Tx, t storage.Task, now time.Time, reason string) error {
	t.LastError = reason
	t.Result = nil
	t.NextAttemptAt = nil
	if t.RetryCount < t.MaxRetries {
		t.RetryCount++
		t.Status = "pending"
		t.StartedAt = nil
		t.CompletedAt = nil
		next := now.Add(retryDelay(t.RetryCount))
		t.NextAttemptAt = &next
	} else {
		t.Status = "dead"
		t.CompletedAt = &now
	}
	return saveTransition(ctx, tx, t, now, "")
}

func (r *redisStruct) RetryTask(ctx context.Context, claim storage.Task, reason string) error {
	return r.withLease(ctx, claim, func(tx *redis.Tx, t storage.Task, now time.Time) error {
		return failAttempt(ctx, tx, t, now, reason)
	})
}

func (r *redisStruct) GetStaleTasks(ctx context.Context) ([]string, error) {
	now, err := redisNow(ctx, r.Client)
	if err != nil {
		return nil, err
	}
	return r.Client.ZRangeByScore(ctx, processingQueue, &redis.ZRangeBy{Min: "-inf", Max: fmt.Sprint(now.UnixMilli()), Count: 100}).Result()
}

func (r *redisStruct) RecoverStaleTask(ctx context.Context, id string) (bool, error) {
	if !validID(id) {
		return false, storage.ErrNotFound
	}
	recovered := false
	err := r.watch(ctx, func(tx *redis.Tx) error {
		recovered = false
		t, err := readTask(ctx, tx, id)
		if errors.Is(err, storage.ErrNotFound) || (err == nil && t.Status != "running") {
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				pipe.ZRem(ctx, processingQueue, id)
				pipe.Del(ctx, leaseKey(id))
				return nil
			})
			return err
		}
		if err != nil {
			return err
		}
		now, err := redisNow(ctx, tx)
		if err != nil {
			return err
		}
		expiry, err := tx.ZScore(ctx, processingQueue, id).Result()
		if errors.Is(err, redis.Nil) {
			return nil
		}
		if err != nil {
			return err
		}
		if expiry > float64(now.UnixMilli()) {
			return nil
		}
		if err := failAttempt(ctx, tx, t, now, "worker lease expired"); err != nil {
			return err
		}
		recovered = true
		return nil
	}, redisTaskKey(id), leaseKey(id))
	return recovered, err
}

func (r *redisStruct) IsCancelled(ctx context.Context, task storage.Task) (bool, error) {
	t, err := readTask(ctx, r.Client, task.ID)
	if err != nil {
		return false, err
	}
	if t.Status == "cancelled" {
		return true, nil
	}
	// Polling also prevents a stale executor from continuing after reassignment.
	token, err := r.Client.Get(ctx, leaseKey(task.ID)).Result()
	if errors.Is(err, redis.Nil) || (err == nil && token != task.LeaseToken) {
		return false, storage.ErrLeaseLost
	}
	return false, err
}

func (r *redisStruct) CancelTask(ctx context.Context, id string) error {
	if !validID(id) {
		return storage.ErrNotFound
	}
	return r.watch(ctx, func(tx *redis.Tx) error {
		t, err := readTask(ctx, tx, id)
		if err != nil {
			return err
		}
		if t.Status == "cancelled" {
			return nil
		}
		if t.Status != "pending" && t.Status != "running" {
			return storage.ErrConflict
		}
		now, err := redisNow(ctx, tx)
		if err != nil {
			return err
		}
		t.Status = "cancelled"
		t.CompletedAt = &now
		t.NextAttemptAt = nil
		return saveTransition(ctx, tx, t, now, "")
	}, redisTaskKey(id), leaseKey(id))
}
