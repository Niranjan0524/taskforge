package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Niranjan0524/taskforge/server/internals/Storage/redisStore"
	"github.com/Niranjan0524/taskforge/server/internals/config"
	"github.com/Niranjan0524/taskforge/server/internals/handlers"
	"github.com/Niranjan0524/taskforge/server/internals/handlers/webSockets"
	"github.com/Niranjan0524/taskforge/server/internals/worker"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/redis/go-redis/v9"
)

func main() {
	_ = godotenv.Load()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	redisOptions, err := config.RedisOptionsFromEnv()
	if err != nil {
		log.Fatal("invalid Redis config: ", err)
	}
	rdb := redis.NewClient(redisOptions)
	defer rdb.Close()
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Fatal("connect to Redis: ", err)
	}
	store := redisStore.NewRedisStore(rdb)
	count, err := config.WorkerCount(true)
	if err != nil {
		log.Fatal(err)
	}

	go webSockets.WsHub.Run()
	go webSockets.StartTaskStatusSubscriber(ctx, rdb)
	workerDone := make(chan struct{})
	if count > 0 {
		go func() {
			defer close(workerDone)
			_ = worker.NewWorkerPool(store, count, rdb).Start(ctx)
		}()
	} else {
		close(workerDone)
	}

	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery(), corsMiddleware())
	router.GET("/test", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"message": "Working", "ClientIp": ctx.ClientIP()})
	})
	router.GET("/healthz", func(c *gin.Context) {
		timeout, stop := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer stop()
		if err := rdb.Ping(timeout).Err(); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// This is intentionally a single-operator local demo, not an authenticated public service.
	router.POST("/api/task", handlers.CreateTask(store))
	router.GET("/api/task/:id/status", handlers.GetTaskStatus(store))
	router.GET("/api/task/:id", handlers.GetTask(store))
	router.GET("/api/tasks", handlers.GetAllTasks(store))
	router.DELETE("/api/tasks/:id", handlers.DeleteTask(store))
	router.DELETE("/api/tasks/cancel/:id", handlers.CancelTask(store))
	router.GET("/ws", webSockets.WebSocketHandler)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	host := os.Getenv("HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	server := &http.Server{Addr: host + ":" + port, Handler: router, ReadHeaderTimeout: 5 * time.Second}
	errs := make(chan error, 1)
	go func() { errs <- server.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("HTTP server: %v", err)
		}
		cancel()
	}
	shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := server.Shutdown(shutdown); err != nil {
		log.Printf("HTTP shutdown: %v", err)
	}
	select {
	case <-workerDone:
	case <-shutdown.Done():
		log.Print("worker shutdown deadline reached; leases will be recovered")
	}
}

func corsMiddleware() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		origin := ctx.Request.Header.Get("Origin")
		if origin != "" && !config.OriginAllowed(origin) {
			ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "origin not allowed"})
			return
		}
		if origin != "" {
			ctx.Writer.Header().Set("Access-Control-Allow-Origin", origin)
			ctx.Writer.Header().Set("Vary", "Origin")
		}
		ctx.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		ctx.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if ctx.Request.Method == http.MethodOptions {
			ctx.AbortWithStatus(http.StatusNoContent)
			return
		}
		ctx.Next()
	}
}
