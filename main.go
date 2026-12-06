package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("service stopped unexpectedly", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := redis.NewClient(&redis.Options{
		Addr: env("REDIS_ADDR", "127.0.0.1:6379"), Password: os.Getenv("REDIS_PASSWORD"),
		PoolSize: 32, MaxRetries: -1, DialTimeout: time.Second,
		ReadTimeout: time.Second, WriteTimeout: time.Second,
	})
	defer client.Close()
	app := newService(redisStore{client: client}, 16, 512)
	defer app.close()
	server := &http.Server{
		Addr: env("HTTP_ADDR", ":8080"), Handler: app.routes(),
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 4 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 45 * time.Second,
	}
	profiler := &http.Server{
		Addr: env("PPROF_ADDR", "127.0.0.1:6060"), Handler: profileRoutes(),
		ReadHeaderTimeout: 2 * time.Second, IdleTimeout: 30 * time.Second,
	}
	defer profiler.Close()
	go func() {
		if err := profiler.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("profiler unavailable", "error", err)
		}
	}()
	slog.Info("serving HTTP", "address", server.Addr, "redis", client.Options().Addr,
		"window", windowSize, "anomaly_threshold", threshold, "workers", 16)
	exited := make(chan error, 1)
	go func() { exited <- server.ListenAndServe() }()
	select {
	case err := <-exited:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func profileRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.Handle("GET /debug/pprof/heap", pprof.Handler("heap"))
	return mux
}
