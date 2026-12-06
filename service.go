package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const timeFormat = time.RFC3339Nano

var validStream = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

type measurement struct {
	Timestamp string   `json:"timestamp"`
	CPU       *float64 `json:"cpu"`
	RPS       *float64 `json:"rps"`
}

type task struct {
	ctx    context.Context
	stream string
	event  *sample
	cache  bool
	local  bool
	reply  chan outcome
}

type outcome struct {
	analysis   analysis
	cacheState string
	err        error
}

type service struct {
	store   redisStore
	queue   chan task
	workers sync.WaitGroup
	cancel  context.CancelFunc
	monitor monitoring
	local   resultCache
}

func newService(store redisStore, workers, queueSize int) *service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &service{
		store: store, queue: make(chan task, queueSize), cancel: cancel,
		monitor: newMonitoring(),
	}
	for range workers {
		s.workers.Add(1)
		go s.work(ctx)
	}
	return s
}

func (s *service) close() {
	s.cancel()
	s.workers.Wait()
}

func (s *service) work(ctx context.Context) {
	defer s.workers.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.queue:
			if job.ctx.Err() != nil {
				continue
			}
			var result outcome
			if job.event != nil {
				result.analysis, result.err = s.store.append(job.ctx, job.stream, *job.event)
				if result.err == nil {
					s.monitor.observations.Inc()
					if result.analysis.Anomaly {
						s.monitor.anomalies.Inc()
					}
				}
			} else {
				result = s.readAnalysis(job)
				s.monitor.cache.WithLabelValues(result.cacheState).Inc()
			}
			job.reply <- result
		}
	}
}

func (s *service) readAnalysis(job task) outcome {
	started := time.Now()
	if job.local {
		if cached, ok := s.local.get(job.stream, started); ok {
			return outcome{analysis: cached, cacheState: "local"}
		}
	}
	result, state, err := s.store.current(job.ctx, job.stream, job.cache)
	if err == nil && job.local {
		s.local.put(job.stream, result, started)
	}
	return outcome{analysis: result, cacheState: state, err: err}
}

func (s *service) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.monitor.registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
		defer cancel()
		if err := s.store.client.Ping(ctx).Err(); err != nil {
			writeError(w, http.StatusServiceUnavailable, "Redis unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("POST /ingest", s.measured(s.handle))
	mux.HandleFunc("GET /analyze", s.measured(s.handle))
	return mux
}

func (s *service) measured(handler func(http.ResponseWriter, *http.Request) int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		status := handler(w, r)
		s.monitor.requests.WithLabelValues(r.Method, r.URL.Path, fmt.Sprint(status)).Inc()
		s.monitor.latency.WithLabelValues(r.Method, r.URL.Path).Observe(time.Since(start).Seconds())
	}
}

func (s *service) handle(w http.ResponseWriter, r *http.Request) int {
	stream := r.URL.Query().Get("stream")
	if stream == "" {
		stream = "default"
	}
	if !validStream.MatchString(stream) {
		return writeError(w, http.StatusBadRequest, "invalid stream name")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()
	cacheMode := r.URL.Query().Get("cache")
	job := task{
		ctx: ctx, stream: stream, cache: cacheMode != "off",
		local: cacheMode == "local", reply: make(chan outcome, 1),
	}
	if r.Method == http.MethodPost {
		event, err := readSample(w, r)
		if err != nil {
			return writeError(w, http.StatusBadRequest, err.Error())
		}
		job.event = &event
	}
	select {
	case s.queue <- job:
	default:
		s.monitor.rejected.Inc()
		w.Header().Set("Retry-After", "1")
		return writeError(w, http.StatusServiceUnavailable, "ingestion queue full")
	}
	select {
	case result := <-job.reply:
		if result.cacheState != "" {
			w.Header().Set("X-Stream-Cache", result.cacheState)
		}
		switch {
		case errors.Is(result.err, errEmpty):
			return writeError(w, http.StatusNotFound, "stream is empty")
		case result.err != nil:
			slog.Warn("analysis request failed", "method", r.Method, "error", result.err)
			return writeError(w, http.StatusServiceUnavailable, "analysis unavailable")
		default:
			writeJSON(w, http.StatusOK, result.analysis)
			return http.StatusOK
		}
	case <-ctx.Done():
		return writeError(w, http.StatusGatewayTimeout, "analysis deadline exceeded")
	}
}

func parseTimestamp(value string) (time.Time, error) {
	return time.Parse(timeFormat, value)
}

func readSample(w http.ResponseWriter, r *http.Request) (sample, error) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var body measurement
	if err := decoder.Decode(&body); err != nil {
		return sample{}, errors.New("expected JSON with timestamp, cpu and rps")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return sample{}, errors.New("expected exactly one JSON object")
	}
	timestamp, err := parseTimestamp(body.Timestamp)
	if err != nil {
		return sample{}, errors.New("timestamp must be RFC3339")
	}
	if body.CPU == nil || body.RPS == nil || *body.CPU < 0 || *body.CPU > 100 || *body.RPS < 0 || *body.RPS > 1e9 {
		return sample{}, errors.New("cpu must be 0..100 and rps 0..1000000000")
	}
	return sample{Timestamp: timestamp.UTC(), CPU: *body.CPU, RPS: *body.RPS}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) int {
	writeJSON(w, status, map[string]string{"error": message})
	return status
}

type monitoring struct {
	registry     *prometheus.Registry
	requests     *prometheus.CounterVec
	latency      *prometheus.HistogramVec
	observations prometheus.Counter
	anomalies    prometheus.Counter
	cache        *prometheus.CounterVec
	rejected     prometheus.Counter
}

func newMonitoring() monitoring {
	m := monitoring{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "streamlab_http_requests_total", Help: "Completed API requests.",
		}, []string{"method", "route", "status"}),
		latency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "streamlab_http_request_duration_seconds", Help: "Time spent handling API requests.",
			Buckets: []float64{.00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5},
		}, []string{"method", "route"}),
		observations: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "streamlab_observations_total", Help: "Observations processed successfully.",
		}),
		anomalies: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "streamlab_anomalies_total", Help: "Observations crossing either anomaly threshold.",
		}),
		cache: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "streamlab_cache_reads_total", Help: "Analysis cache read outcomes.",
		}, []string{"result"}),
		rejected: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "streamlab_queue_rejected_total", Help: "Requests rejected by the bounded queue.",
		}),
	}
	m.registry.MustRegister(m.requests, m.latency, m.observations, m.anomalies, m.cache,
		m.rejected, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}
