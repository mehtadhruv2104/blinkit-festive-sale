package platform

import (
	"fmt"
	"io"
	"sort"
	"sync"
)

// A small Prometheus text exporter covering RED: rate, errors, duration.
var buckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

type series struct {
	count   uint64
	sum     float64
	buckets []uint64
}

var (
	mu       sync.Mutex
	requests = map[string]*series{}
	counters = map[string]uint64{}
)

// Inc adds one to a named counter, for example `reservations_total{result="ok"}`.
func Inc(name string) {
	mu.Lock()
	counters[name]++
	mu.Unlock()
}

func observe(service, route string, status int, seconds float64) {
	key := fmt.Sprintf(`service="%s",route="%s",status="%d"`, service, route, status)
	mu.Lock()
	defer mu.Unlock()
	s := requests[key]
	if s == nil {
		s = &series{buckets: make([]uint64, len(buckets))}
		requests[key] = s
	}
	s.count++
	s.sum += seconds
	for i, b := range buckets {
		if seconds <= b {
			s.buckets[i]++
		}
	}
}

func writeMetrics(w io.Writer) {
	mu.Lock()
	defer mu.Unlock()
	keys := make([]string, 0, len(requests))
	for k := range requests {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintln(w, "# TYPE http_request_duration_seconds histogram")
	for _, k := range keys {
		s := requests[k]
		for i, b := range buckets {
			fmt.Fprintf(w, "http_request_duration_seconds_bucket{%s,le=\"%g\"} %d\n", k, b, s.buckets[i])
		}
		fmt.Fprintf(w, "http_request_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", k, s.count)
		fmt.Fprintf(w, "http_request_duration_seconds_sum{%s} %g\n", k, s.sum)
		fmt.Fprintf(w, "http_request_duration_seconds_count{%s} %d\n", k, s.count)
	}
	for k, v := range counters {
		fmt.Fprintf(w, "%s %d\n", k, v)
	}
}
