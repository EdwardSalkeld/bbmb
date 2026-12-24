package queue

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func BenchmarkListAvailableQueues(b *testing.B) {
	m := NewManager()
	// The same benchmark file runs against releases before discovery existed.
	discovery, ok := any(m).(interface{ ListAvailableQueues(string) []string })
	if !ok {
		b.Skip("discovery unavailable")
	}
	for i := range 1000 {
		name := fmt.Sprintf("jobs.%04d", i)
		if err := m.EnsureQueue(name); err != nil {
			b.Fatal(err)
		}
		if i%100 == 0 {
			q, _ := m.GetQueue(name)
			if err := q.Add(&Message{ID: name}); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if len(discovery.ListAvailableQueues("jobs.")) != 10 {
			b.Fatal("expected 10 available queues")
		}
	}
}

func BenchmarkRequeueTimedOut(b *testing.B) {
	for _, pending := range []int{0, 10000} {
		for _, leased := range []int{0, 10} {
			b.Run(fmt.Sprintf("Pending%d/Leased%d", pending, leased), func(b *testing.B) {
				q := NewQueue("jobs")
				for range pending + leased {
					if err := q.Add(&Message{}); err != nil {
						b.Fatal(err)
					}
				}
				for range leased {
					if _, err := q.PickupWithReceipt(3600, 0); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					if q.RequeueTimedOut() != 0 {
						b.Fatal("unexpected lease expiry")
					}
				}
			})
		}
	}
}

// Keep queue depth and database size bounded so faster revisions do not
// accumulate more backlog during a timed sample.
func BenchmarkDelivery(b *testing.B) {
	b.Run("Async", func(b *testing.B) { benchmarkDelivery(b, false) })
	b.Run("Sync", func(b *testing.B) { benchmarkDelivery(b, true) })
}

func benchmarkDelivery(b *testing.B, syncWrites bool) {
	m, err := OpenManager(filepath.Join(b.TempDir(), "queue.db"), syncWrites)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := m.Close(); err != nil {
			b.Error(err)
		}
	})
	if err := m.EnsureQueue("jobs"); err != nil {
		b.Fatal(err)
	}
	q, _ := m.GetQueue("jobs")
	content := strings.Repeat("x", 1024)
	checksum := strings.Repeat("a", 64)
	var enqueue, pickup, ack time.Duration
	for b.Loop() {
		start := time.Now()
		msg, err := NewMessage(content, checksum)
		if err != nil {
			b.Fatal(err)
		}
		if err := q.Add(msg); err != nil {
			b.Fatal(err)
		}
		added := time.Now()
		d, err := q.PickupWithReceipt(30, 0)
		if err != nil {
			b.Fatal(err)
		}
		leased := time.Now()
		if err := q.Acknowledge(d.ID, d.Receipt); err != nil {
			b.Fatal(err)
		}
		done := time.Now()
		enqueue += added.Sub(start)
		pickup += leased.Sub(added)
		ack += done.Sub(leased)
	}
	b.ReportMetric(float64(enqueue)/float64(b.N), "enqueue-ns/op")
	b.ReportMetric(float64(pickup)/float64(b.N), "pickup-ns/op")
	b.ReportMetric(float64(ack)/float64(b.N), "ack-ns/op")
}
