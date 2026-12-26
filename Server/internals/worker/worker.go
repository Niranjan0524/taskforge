package worker

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	storage "github.com/Niranjan0524/taskforge/server/internals/Storage"
	"github.com/Niranjan0524/taskforge/server/internals/handlers/webSockets"
	"github.com/redis/go-redis/v9"
)

type WorkerPool struct {
	store      storage.Storage
	workerSize int
	redis      *redis.Client
}

func NewWorkerPool(store storage.Storage, workerSize int, redisClient *redis.Client) *WorkerPool {
	return &WorkerPool{store: store, workerSize: workerSize, redis: redisClient}
}

func (p *WorkerPool) Start(ctx context.Context) error {
	if err := webSockets.PublishWorkerStatus(ctx, p.redis, "started"); err != nil {
		log.Printf("worker status: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.runRecoveryWorker(ctx)
	}()
	for i := 1; i <= p.workerSize; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			p.runWorker(ctx, id)
		}(i)
	}
	<-ctx.Done()
	wg.Wait()
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := webSockets.PublishWorkerStatus(stopCtx, p.redis, "stopped"); err != nil {
		log.Printf("worker status: %v", err)
	}
	return ctx.Err()
}

func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (p *WorkerPool) runWorker(ctx context.Context, workerID int) {
	log.Printf("worker %d started", workerID)
	for ctx.Err() == nil {
		task, err := p.store.PopTask(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("worker %d claim: %v", workerID, err)
			if !wait(ctx, time.Second) {
				return
			}
			continue
		}
		if task.ID == "" {
			if !wait(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		result, err := p.executeWithLease(ctx, task)
		if ctx.Err() != nil {
			return
		} // Leave lease for another worker to recover.
		if errors.Is(err, ErrCancelled) || errors.Is(err, storage.ErrLeaseLost) || errors.Is(err, context.Canceled) {
			continue // Cancellation and lease loss cannot be overwritten by stale attempts.
		}
		if err != nil {
			if retryErr := p.store.RetryTask(ctx, task, err.Error()); retryErr != nil && !errors.Is(retryErr, storage.ErrLeaseLost) {
				log.Printf("worker %d retry %s: %v", workerID, task.ID, retryErr)
			}
			continue
		}
		if err := p.store.MarkTaskCompleted(ctx, task, result); err != nil && !errors.Is(err, storage.ErrLeaseLost) {
			log.Printf("worker %d complete %s: %v", workerID, task.ID, err)
		}
	}
}

func (p *WorkerPool) executeWithLease(ctx context.Context, task storage.Task) (map[string]interface{}, error) {
	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	renewalDone := make(chan struct{})
	leaseLost := make(chan struct{}, 1)
	go func() {
		defer close(renewalDone)
		ticker := time.NewTicker(storage.LeaseDuration / 3)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-taskCtx.Done():
				return
			case <-ticker.C:
				if err := p.store.RenewTaskLease(taskCtx, task); err != nil {
					log.Printf("lease lost: task=%s error=%v", task.ID, err)
					leaseLost <- struct{}{}
					cancel()
					return
				}
			}
		}
	}()
	result, err := ExecuteTask(p.store, taskCtx, task)
	close(done)
	<-renewalDone
	select {
	case <-leaseLost:
		return nil, storage.ErrLeaseLost
	default:
		return result, err
	}
}

func (p *WorkerPool) runRecoveryWorker(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		tasks, err := p.store.GetStaleTasks(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("recovery scan: %v", err)
		}
		for _, id := range tasks {
			if recovered, err := p.store.RecoverStaleTask(ctx, id); err != nil && ctx.Err() == nil {
				log.Printf("recover %s: %v", id, err)
			} else if recovered {
				log.Printf("recovered expired lease: task=%s", id)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
