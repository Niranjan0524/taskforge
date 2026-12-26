package storage

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound  = errors.New("task not found")
	ErrConflict  = errors.New("task is not in a valid state for this operation")
	ErrLeaseLost = errors.New("task lease lost")
)

const LeaseDuration = 30 * time.Second

type Task struct {
	ID            string                 `json:"id"`
	Type          string                 `json:"type"`
	Payload       map[string]interface{} `json:"payload"`
	Priority      int                    `json:"priority"`
	Status        string                 `json:"status"`
	RetryCount    int                    `json:"retry_count"`
	MaxRetries    int                    `json:"max_retries"`
	CreatedAt     time.Time              `json:"created_at"`
	StartedAt     *time.Time             `json:"started_at"`
	CompletedAt   *time.Time             `json:"completed_at"`
	NextAttemptAt *time.Time             `json:"next_attempt_at,omitempty"`
	LastError     string                 `json:"last_error,omitempty"`
	Result        map[string]interface{} `json:"result,omitempty"`
	// LeaseToken is an internal fencing token, never exposed by REST or WebSockets.
	LeaseToken string `json:"-"`
}

type Storage interface {
	CreateTask(ctx context.Context, task Task) error
	GetTask(ctx context.Context, taskId string) (error, Task)
	GetTaskStatus(ctx context.Context, taskId string) (string, error)
	GetAllTasks(ctx context.Context) ([]Task, error)
	DeleteTask(ctx context.Context, taskId string) error
	// PopTask atomically claims a task, marks it running and assigns a lease.
	PopTask(ctx context.Context) (Task, error)
	RenewTaskLease(ctx context.Context, task Task) error
	RecoverStaleTask(ctx context.Context, taskId string) (bool, error)
	RetryTask(ctx context.Context, task Task, reason string) error
	MarkTaskCompleted(ctx context.Context, task Task, result map[string]interface{}) error
	GetStaleTasks(ctx context.Context) ([]string, error)
	IsCancelled(ctx context.Context, task Task) (bool, error)
	CancelTask(ctx context.Context, taskId string) error
}
