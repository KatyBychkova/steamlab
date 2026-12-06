package main

import (
	"math"
	"math/rand"
	"testing"
)

func TestForecastAndClassification(t *testing.T) {
	history := make([]sample, ringSize)
	for i := range windowSize {
		history[i] = sample{CPU: 40, RPS: 500}
	}
	history[windowSize] = sample{CPU: 90, RPS: 500}
	warming := analyze("test", 50, history[:50])
	if warming.Ready || warming.Anomaly {
		t.Fatal("classification should wait for 50 reference observations")
	}
	result := analyze("test", 51, history)
	if !result.Ready || !result.CPU.Anomaly || result.RPS.Anomaly || result.CPU.ZScore != nil {
		t.Fatalf("unexpected zero-variance classification: %+v", result)
	}
	if math.Abs(result.NextCPUForecast-41) > 1e-9 {
		t.Fatalf("forecast = %.8f, want 41", result.NextCPUForecast)
	}
}

func TestSyntheticQuality(t *testing.T) {
	const count = 1500
	rng := rand.New(rand.NewSource(42))
	history := make([]sample, 0, ringSize)
	var tp, tn, fp, fn, normals int
	var cpuAPE, rpsAPE float64
	for i := range count {
		spike := i >= windowSize && i%33 == 32
		event := sample{
			CPU: 40 + 4*(rng.Float64()-0.5) + 1.5*math.Sin(float64(i)/120),
			RPS: 500 + 16*(rng.Float64()-0.5) + 9*math.Sin(float64(i)/150),
		}
		if spike {
			event.CPU += 35
			event.RPS += 350
		}
		history = append(history, event)
		result := analyze("synthetic", int64(i+1), history)
		if len(history) > windowSize {
			history = history[1:]
		}
		if !result.Ready {
			continue
		}
		switch {
		case spike && result.Anomaly:
			tp++
		case spike:
			fn++
		case result.Anomaly:
			fp++
		default:
			tn++
		}
		if !spike {
			normals++
			cpuAPE += math.Abs(result.CPU.Mean-event.CPU) / event.CPU
			rpsAPE += math.Abs(result.RPS.Mean-event.RPS) / event.RPS
		}
	}
	cpuAccuracy := 100 * (1 - cpuAPE/float64(normals))
	rpsAccuracy := 100 * (1 - rpsAPE/float64(normals))
	fpr := 100 * float64(fp) / float64(fp+tn)
	recall := 100 * float64(tp) / float64(tp+fn)
	t.Logf("events=%d warmup=%d TP=%d TN=%d FP=%d FN=%d", count, windowSize, tp, tn, fp, fn)
	t.Logf("accuracy_cpu=%.2f%% accuracy_rps=%.2f%% false_positive_rate=%.2f%% recall=%.2f%%",
		cpuAccuracy, rpsAccuracy, fpr, recall)
	if cpuAccuracy <= 70 || rpsAccuracy <= 70 || fpr >= 10 || recall < 90 {
		t.Fatal("synthetic quality goals not met")
	}
}
