package main

import (
	"math"
	"time"
)

const (
	windowSize = 50
	ringSize   = windowSize + 1
	threshold  = 2.0
)

type sample struct {
	Timestamp time.Time `json:"timestamp"`
	CPU       float64   `json:"cpu"`
	RPS       float64   `json:"rps"`
}

type summary struct {
	Mean    float64  `json:"mean"`
	Sigma   float64  `json:"sigma"`
	ZScore  *float64 `json:"z_score"`
	Anomaly bool     `json:"anomaly"`
}

type analysis struct {
	Stream          string  `json:"stream"`
	Sequence        int64   `json:"sequence"`
	Latest          sample  `json:"latest"`
	BaselineSize    int     `json:"baseline_size"`
	Ready           bool    `json:"ready"`
	CPU             summary `json:"cpu"`
	RPS             summary `json:"rps"`
	NextCPUForecast float64 `json:"next_cpu_forecast"`
	NextRPSForecast float64 `json:"next_rps_forecast"`
	Anomaly         bool    `json:"anomaly"`
}

type moments struct {
	count int
	mean  float64
	m2    float64
}

func (m *moments) add(value float64) {
	m.count++
	delta := value - m.mean
	m.mean += delta / float64(m.count)
	m.m2 += delta * (value - m.mean)
}

func (m moments) classify(value float64) summary {
	result := summary{Mean: m.mean}
	if m.count > 0 {
		result.Sigma = math.Sqrt(math.Max(0, m.m2/float64(m.count)))
	}
	if m.count != windowSize {
		return result
	}
	if result.Sigma <= 1e-9 {
		result.Anomaly = math.Abs(value-m.mean) > 1e-9
		return result
	}
	z := (value - m.mean) / result.Sigma
	result.ZScore = &z
	result.Anomaly = math.Abs(z) > threshold
	return result
}

// history is ordered by Redis arrival and includes the observation being scored.
func analyze(stream string, sequence int64, history []sample) analysis {
	baselineSize := len(history) - 1
	latest := history[baselineSize]
	var cpu, rps moments
	for _, event := range history[:baselineSize] {
		cpu.add(event.CPU)
		rps.add(event.RPS)
	}
	result := analysis{
		Stream: stream, Sequence: sequence, Latest: latest,
		BaselineSize: baselineSize, Ready: baselineSize == windowSize,
		CPU: cpu.classify(latest.CPU), RPS: rps.classify(latest.RPS),
	}
	result.Anomaly = result.CPU.Anomaly || result.RPS.Anomaly
	if baselineSize == windowSize {
		cpu, rps = moments{}, moments{}
		for _, event := range history[1:baselineSize] {
			cpu.add(event.CPU)
			rps.add(event.RPS)
		}
	}
	cpu.add(latest.CPU)
	rps.add(latest.RPS)
	result.NextCPUForecast, result.NextRPSForecast = cpu.mean, rps.mean
	return result
}
