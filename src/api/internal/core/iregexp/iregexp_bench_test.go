package iregexp

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// BenchmarkCompilePeakHeap samples the live heap while two cold compilations
// run concurrently. Run with -benchmem to compare allocation volume as well.
func BenchmarkCompilePeakHeap(b *testing.B) {
	cache := NewProgramCache(2)
	cache.maxBytes = defaultProgramCacheBytes
	var next atomic.Int64
	var peak atomic.Uint64
	var base runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&base)

	stopSampler := make(chan struct{})
	var sampler sync.WaitGroup
	sampler.Add(1)
	go func() {
		defer sampler.Done()
		ticker := time.NewTicker(500 * time.Microsecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopSampler:
				return
			case <-ticker.C:
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				if stats.HeapAlloc > base.HeapAlloc {
					delta := stats.HeapAlloc - base.HeapAlloc
					for previous := peak.Load(); delta > previous && !peak.CompareAndSwap(previous, delta); previous = peak.Load() {
					}
				}
			}
		}
	}()

	b.ReportAllocs()
	b.ResetTimer()
	var workers sync.WaitGroup
	workers.Add(2)
	for worker := 0; worker < 2; worker++ {
		go func() {
			defer workers.Done()
			for {
				index := next.Add(1) - 1
				if index >= int64(b.N) {
					return
				}
				pattern := fmt.Sprintf(`%c[A-Z0-9]{255}`, 'A'+rune(index%26))
				if _, err := cache.CompileContext(context.Background(), pattern); err != nil {
					b.Errorf("CompileContext(%q): %v", pattern, err)
					return
				}
			}
		}()
	}
	workers.Wait()
	b.StopTimer()
	close(stopSampler)
	sampler.Wait()
	b.ReportMetric(float64(peak.Load())/(1024*1024), "peak-live-heap-MiB")
}

// BenchmarkCompileWorstCaseLargeClasses exercises a high-state expression
// whose character classes cover most of the safe output alphabet. It is
// intentionally uncached so each iteration measures the full compile path.
func BenchmarkCompileWorstCaseLargeClasses(b *testing.B) {
	pattern := `([!-~]){1,256}`
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if _, err := CompileContext(context.Background(), pattern); err != nil {
			b.Fatalf("CompileContext(worst-case classes): %v", err)
		}
	}
}
