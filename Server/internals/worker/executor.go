package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	storage "github.com/Niranjan0524/taskforge/server/internals/Storage"
)

var ErrCancelled = errors.New("task cancelled")

// ExecuteTask supports a real deterministic checksum task and safe simulated
// handlers. Nothing here sends email or executes arbitrary code.
func ExecuteTask(store storage.Storage, ctx context.Context, task storage.Task) (map[string]interface{}, error) {
	delay := 5 * time.Second
	if value, ok := task.Payload["duration_ms"].(float64); ok {
		if value < 0 || value > 30000 || value != float64(int(value)) {
			return nil, errors.New("duration_ms must be an integer between 0 and 30000")
		}
		delay = time.Duration(value) * time.Millisecond
	}
	if err := waitForTask(store, ctx, task, delay); err != nil {
		return nil, err
	}
	// Deterministic failure makes retry and dead-letter behavior demonstrable.
	if fail, _ := task.Payload["fail"].(bool); fail {
		return nil, errors.New("requested demo failure")
	}
	switch task.Type {
	case "checksum":
		text, ok := task.Payload["text"].(string)
		if !ok {
			return nil, errors.New("checksum requires a string payload.text")
		}
		hash := sha256.Sum256([]byte(text))
		return map[string]interface{}{"sha256": hex.EncodeToString(hash[:]), "bytes": len(text)}, nil
	case "custom":
		return map[string]interface{}{"echo": task.Payload}, nil
	case "send_email", "generate_report", "resize_image":
		return map[string]interface{}{"simulated": true, "type": task.Type}, nil
	default:
		return nil, fmt.Errorf("unsupported task type %q", task.Type)
	}
}

func waitForTask(store storage.Storage, ctx context.Context, task storage.Task, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		cancelled, err := store.IsCancelled(ctx, task)
		if err != nil {
			return err
		}
		if cancelled {
			return ErrCancelled
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return check()
		case <-ticker.C:
			if err := check(); err != nil {
				return err
			}
		}
	}
}
