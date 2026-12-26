package handlers

import (
	"errors"
	"net/http"
	"time"

	storage "github.com/Niranjan0524/taskforge/server/internals/Storage"
	"github.com/Niranjan0524/taskforge/server/internals/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func respondError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		ctx.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
	case errors.Is(err, storage.ErrConflict):
		ctx.JSON(http.StatusConflict, gin.H{"error": "operation not allowed for this task state"})
	default:
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "task operation failed"})
	}
}

func CreateTask(store storage.Storage) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 1<<20)
		var req types.CreateTaskRequest
		if err := ctx.ShouldBindJSON(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid task: type, JSON object payload, priority 0-10 and retries 0-10 required"})
			return
		}
		if req.Type == "checksum" {
			if _, ok := req.Payload["text"].(string); !ok {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "checksum requires a string payload.text"})
				return
			}
		}
		if value, exists := req.Payload["duration_ms"]; exists {
			n, ok := value.(float64)
			if !ok || n < 0 || n > 30000 || n != float64(int(n)) {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "duration_ms must be an integer between 0 and 30000"})
				return
			}
		}
		if value, exists := req.Payload["fail"]; exists {
			if _, ok := value.(bool); !ok {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "fail must be boolean"})
				return
			}
		}
		maxRetries := 3
		if req.MaxRetries != nil {
			maxRetries = *req.MaxRetries
		}
		task := storage.Task{
			ID: uuid.NewString(), Type: req.Type, Payload: req.Payload, Priority: req.Priority,
			Status: "pending", MaxRetries: maxRetries, CreatedAt: time.Now().UTC(),
		}
		if err := store.CreateTask(ctx.Request.Context(), task); err != nil {
			respondError(ctx, err)
			return
		}
		ctx.JSON(http.StatusCreated, task)
	}
}

func GetTask(store storage.Storage) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		err, task := store.GetTask(ctx.Request.Context(), ctx.Param("id"))
		if err != nil {
			respondError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, task)
	}
}

func GetAllTasks(store storage.Storage) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		tasks, err := store.GetAllTasks(ctx.Request.Context())
		if err != nil {
			respondError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, tasks)
	}
}

func GetTaskStatus(store storage.Storage) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		id := ctx.Param("id")
		status, err := store.GetTaskStatus(ctx.Request.Context(), id)
		if err != nil {
			respondError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"id": id, "status": status})
	}
}

func DeleteTask(store storage.Storage) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if err := store.DeleteTask(ctx.Request.Context(), ctx.Param("id")); err != nil {
			respondError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"message": "task deleted"})
	}
}

func CancelTask(store storage.Storage) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if err := store.CancelTask(ctx.Request.Context(), ctx.Param("id")); err != nil {
			respondError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"message": "task cancelled"})
	}
}
