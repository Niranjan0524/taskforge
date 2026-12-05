package worker

import (
	"context"
	"fmt"
	"log"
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
	return &WorkerPool{
		store:      store,
		workerSize: workerSize,
		redis:      redisClient,
	}
}

func (p *WorkerPool) Start(ctx context.Context) error {

	go p.runRecoveryWorker(ctx)
	if err := webSockets.PublishWorkerStatus(ctx, p.redis, "started"); err != nil {
		log.Println("error publishing worker started status:", err)
	}

	for i := 1; i <= p.workerSize; i++ {
		go p.runWorker(ctx, i)
	}

	<-ctx.Done()

	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := webSockets.PublishWorkerStatus(stopCtx, p.redis, "stopped"); err != nil {
		log.Println("error publishing worker stopped status:", err)
	}

	return ctx.Err()
}

func (p *WorkerPool) runWorker(ctx context.Context, workerID int) {
	log.Println("worker started:", workerID)

	for {
		select {
		case <-ctx.Done():
			log.Println("worker stopped:", workerID)
			return
		default:

			task, err := p.store.PopTask(ctx)

			if err != nil {
				if ctx.Err() != nil {
					return
				}

				log.Println("error popping task:", err)
				continue
			}

			if task.ID == "" {
				fmt.Println("No more tasks available")
				continue
			}

			if err := p.store.MarkTaskRunning(ctx, task.ID); err != nil {
				log.Println("error marking task running:", err)
				continue
			}

			if err := p.executeWithLease(ctx, task); err != nil {
				log.Println("error executing task:", err)
				if ctx.Err() != nil {
					// Leave the processing lease for recovery after shutdown or lease loss.
					continue
				}

				// Check if task was cancelled
				if err.Error() == CancelledTaskError {
					log.Println("task was cancelled:", task.ID)
					// Task is already marked as cancelled by the cancel API
					continue
				}

				if retryErr := p.store.RetryTask(ctx, task.ID); retryErr != nil {
					log.Printf("error retrying task %s: %v", task.ID, retryErr)
				}
				continue
			}

			if err := p.store.MarkTaskCompleted(ctx, task.ID); err != nil {
				log.Println("error marking task completed:", err)
			}
		}
	}
}

func (p *WorkerPool) executeWithLease(ctx context.Context, task storage.Task) error {
	taskCtx, cancel := context.WithCancel(ctx)
	stopRenewal := make(chan struct{})
	renewalDone := make(chan struct{})
	go func() {
		defer close(renewalDone)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stopRenewal:
				return
			case <-taskCtx.Done():
				return
			case <-ticker.C:
				if err := p.store.RenewTaskLease(taskCtx, task.ID); err != nil {
					log.Printf("lost lease for task %s: %v", task.ID, err)
					cancel()
					return
				}
			}
		}
	}()
	err := ExecuteTask(p.store, taskCtx, task)
	close(stopRenewal)
	<-renewalDone
	cancel()
	return err
}

func (p *WorkerPool) runRecoveryWorker(ctx context.Context) {
	fmt.Println("Running recovery Routine")
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			staleTasks, err := p.store.GetStaleTasks(ctx)
			if err != nil {
				log.Println("error finding stale tasks:", err)
				continue
			}
			for _, taskID := range staleTasks {
				if _, err := p.store.RecoverStaleTask(ctx, taskID); err != nil {
					log.Printf("error recovering task %s: %v", taskID, err)
				}
			}
		}
	}
}
