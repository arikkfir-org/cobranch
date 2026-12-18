package cluster

import (
	"testing"

	"k8s.io/client-go/rest"
)

// TestWithRate gives a cluster's client clientQPS and clientBurst where its configuration sets no rate, and keeps a
// rate the configuration sets.
func TestWithRate(t *testing.T) {
	tests := []struct {
		name      string
		qps       float32
		burst     int
		wantQPS   float32
		wantBurst int
	}{
		{name: "no rate", wantQPS: clientQPS, wantBurst: clientBurst},
		{name: "a rate of its own", qps: 20, burst: 30, wantQPS: 20, wantBurst: 30},
		{name: "only a burst of its own", burst: 30, wantQPS: clientQPS, wantBurst: 30},
		{name: "no limit at all", qps: -1, burst: 1, wantQPS: -1, wantBurst: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &rest.Config{Host: "https://cluster.example.com", QPS: tt.qps, Burst: tt.burst}
			got := withRate(cfg)
			if got.QPS != tt.wantQPS || got.Burst != tt.wantBurst {
				t.Errorf("withRate() rate = %v, burst %d, want %v, burst %d", got.QPS, got.Burst, tt.wantQPS, tt.wantBurst)
			}
			if cfg.QPS != tt.qps || cfg.Burst != tt.burst {
				t.Errorf("withRate() changed its argument to rate %v, burst %d", cfg.QPS, cfg.Burst)
			}
		})
	}
}
