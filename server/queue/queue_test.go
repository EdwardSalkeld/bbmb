package queue

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestNewMessage(t *testing.T) {
	msg, err := NewMessage("test content", "checksum123")
	if err != nil {
		t.Fatalf("Failed to create message: %v", err)
	}

	if msg.ID == "" {
		t.Error("Message ID should not be empty")
	}

	if msg.Content != "test content" {
		t.Errorf("Expected content 'test content', got '%s'", msg.Content)
	}

	if msg.Checksum != "checksum123" {
		t.Errorf("Expected checksum 'checksum123', got '%s'", msg.Checksum)
	}

	if msg.State != StateAvailable {
		t.Errorf("New message should be in StateAvailable, got %v", msg.State)
	}
}

func TestQueueAddAndPickup(t *testing.T) {
	q := NewQueue("test-queue")

	msg1, _ := NewMessage("message 1", "check1")
	msg2, _ := NewMessage("message 2", "check2")

	q.Add(msg1)
	q.Add(msg2)

	if q.Size() != 2 {
		t.Errorf("Expected queue size 2, got %d", q.Size())
	}

	pickedMsg, err := q.PickupWithReceipt(10, 0)
	if err != nil {
		t.Fatalf("Failed to pickup message: %v", err)
	}

	if pickedMsg.ID != msg1.ID {
		t.Error("Should pickup first message (FIFO)")
	}

	if pickedMsg.State != StatePickedUp {
		t.Error("Picked up message should be in StatePickedUp")
	}

	if q.AvailableCount() != 1 {
		t.Errorf("Expected 1 available message, got %d", q.AvailableCount())
	}
}

func TestQueueEmpty(t *testing.T) {
	q := NewQueue("test-queue")

	_, err := q.PickupWithReceipt(10, 0)
	if err != ErrQueueEmpty {
		t.Errorf("Expected ErrQueueEmpty, got %v", err)
	}
}

func TestQueueDelete(t *testing.T) {
	q := NewQueue("test-queue")

	msg, _ := NewMessage("message", "check")
	q.Add(msg)

	delivery, err := q.PickupWithReceipt(30, 0)
	if err != nil || delivery.ID != msg.ID {
		t.Fatalf("pickup: %v %v", delivery, err)
	}
	if err := q.Acknowledge(msg.ID, delivery.Receipt); err != nil {
		t.Fatalf("Failed to delete message: %v", err)
	}

	if q.Size() != 0 {
		t.Errorf("Expected queue size 0 after delete, got %d", q.Size())
	}
}

func TestQueueDeleteNotFound(t *testing.T) {
	q := NewQueue("test-queue")

	err := q.Acknowledge("non-existent-id", "receipt")
	if err != ErrMessageNotFound {
		t.Errorf("Expected ErrMessageNotFound, got %v", err)
	}
}

func TestQueueRequeueTimedOut(t *testing.T) {
	q := NewQueue("test-queue")

	msg, _ := NewMessage("message", "check")
	q.Add(msg)

	q.PickupWithReceipt(0, 0)

	count := q.RequeueTimedOut()
	if count != 1 {
		t.Errorf("Expected 1 message to be requeued, got %d", count)
	}

	if msg.State != StateAvailable {
		t.Error("Timed out message should be back to StateAvailable")
	}

	if q.AvailableCount() != 1 {
		t.Errorf("Expected 1 available message after requeue, got %d", q.AvailableCount())
	}
}

func TestReceiptOwnership(t *testing.T) {
	q := NewQueue("jobs")
	msg, _ := NewMessage("work", "check")
	q.Add(msg)
	first, err := q.PickupWithReceipt(0, 0)
	if err != nil || first.Receipt == "" {
		t.Fatalf("first pickup: %v %v", first, err)
	}
	// Expiry is enforced even before the periodic scanner runs.
	if err := q.Acknowledge(first.ID, first.Receipt); err != ErrMessageNotFound {
		t.Fatalf("expired receipt: %v", err)
	}
	q.RequeueTimedOut()

	second, err := q.PickupWithReceipt(60, 0)
	if err != nil || second.ID != first.ID || second.Receipt == first.Receipt {
		t.Fatalf("redelivery: %v %v", second, err)
	}
	for _, receipt := range []string{"", first.Receipt, "wrong"} {
		if err := q.Acknowledge(second.ID, receipt); err != ErrMessageNotFound {
			t.Fatalf("accepted invalid receipt: %v", err)
		}
	}

	if err := q.Acknowledge(second.ID, second.Receipt); err != nil {
		t.Fatal(err)
	}
	if q.Size() != 0 {
		t.Fatal("acknowledged message retained")
	}
}

func TestQueueConcurrency(t *testing.T) {
	const total, pickups = 100, 50
	q := NewQueue("test-queue")
	results := make(chan string, pickups)
	var wg sync.WaitGroup
	for range pickups {
		wg.Go(func() {
			msg, err := q.PickupWithReceipt(30, 5)
			if err != nil {
				t.Errorf("pickup: %v", err)
				return
			}
			results <- msg.ID
		})
	}

	pending := make(map[string]bool, total)
	for range total {
		msg, err := NewMessage("message", "check")
		if err != nil {
			t.Fatal(err)
		}
		pending[msg.ID] = true
		if err := q.Add(msg); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	close(results)
	for id := range results {
		if !pending[id] {
			t.Fatalf("duplicate or unknown pickup %q", id)
		}
		delete(pending, id)
	}
	if len(pending) != total-pickups {
		t.Errorf("got %d distinct pickups, want %d", total-len(pending), pickups)
	}
	if got := q.Size(); got != total {
		t.Errorf("size = %d, want %d", got, total)
	}
	if got := q.AvailableCount(); got != total-pickups {
		t.Errorf("available = %d, want %d", got, total-pickups)
	}
}

func TestQueuePickupWithReceiptWakesOnAdd(t *testing.T) {
	q := NewQueue("test-queue")

	done := make(chan *Message, 1)
	go func() {
		msg, err := q.PickupWithReceipt(10, 1)
		if err != nil {
			done <- nil
			return
		}
		done <- msg
	}()

	time.Sleep(50 * time.Millisecond)

	msg, _ := NewMessage("hello", "check")
	q.Add(msg)

	select {
	case picked := <-done:
		if picked == nil {
			t.Fatal("expected pickup to succeed after add")
		}
		if picked.ID != msg.ID {
			t.Fatalf("expected message %s, got %s", msg.ID, picked.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pickup")
	}
}

func TestQueuePickupWithReceiptTimesOut(t *testing.T) {
	q := NewQueue("test-queue")

	start := time.Now()
	_, err := q.PickupWithReceipt(10, 1)
	elapsed := time.Since(start)
	if err != ErrQueueEmpty {
		t.Fatalf("expected ErrQueueEmpty, got %v", err)
	}
	if elapsed < 900*time.Millisecond {
		t.Fatalf("pickup returned too quickly: %v", elapsed)
	}
}

func TestQueuePickupWithReceiptMultipleWaiters(t *testing.T) {
	q := NewQueue("test-queue")

	const waiters = 3
	var wg sync.WaitGroup
	wg.Add(waiters)

	results := make(chan error, waiters)
	for i := 0; i < waiters; i++ {
		go func() {
			defer wg.Done()
			_, err := q.PickupWithReceipt(10, 2)
			results <- err
		}()
	}

	time.Sleep(100 * time.Millisecond)
	for i := 0; i < waiters; i++ {
		msg, _ := NewMessage("message", "check")
		q.Add(msg)
	}

	wg.Wait()
	close(results)

	for err := range results {
		if err != nil {
			t.Fatalf("expected waiter to receive message, got err %v", err)
		}
	}
}

func TestDeleteClearsUnusedSlot(t *testing.T) {
	q := NewQueue("jobs")
	first, _ := NewMessage("first", "check")
	last, _ := NewMessage("last", "check")
	q.Add(first)
	q.Add(last)
	backing := q.messages
	for _, msg := range []*Message{first, last} {
		delivery, err := q.PickupWithReceipt(30, 0)
		if err != nil || delivery.ID != msg.ID {
			t.Fatalf("pickup: %v %v", delivery, err)
		}
		if err := q.Acknowledge(msg.ID, delivery.Receipt); err != nil {
			t.Fatal(err)
		}
		if backing[q.Size()] != nil {
			t.Fatalf("unused slot still referenced after deleting %s", msg.Content)
		}
	}
}

func TestAvailableQueues(t *testing.T) {
	m := NewManager()
	for _, name := range []string{"jobs.z", "jobs.a", "jobs.empty", "other"} {
		if err := m.EnsureQueue(name); err != nil {
			t.Fatal(err)
		}
		if name != "jobs.empty" {
			q, _ := m.GetQueue(name)
			if err := q.Add(&Message{ID: name}); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(prefix string, want ...string) {
		t.Helper()
		if got := m.ListAvailableQueues(prefix); !slices.Equal(got, want) {
			t.Fatalf("%q: got %v, want %v", prefix, got, want)
		}
	}
	check("", "jobs.a", "jobs.z", "other")
	check("jobs.", "jobs.a", "jobs.z")
	check("missing")
	q, _ := m.GetQueue("jobs.a")
	first, err := q.PickupWithReceipt(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	check("jobs.", "jobs.z")
	q.RequeueTimedOut()
	check("jobs.", "jobs.a", "jobs.z")
	next, err := q.PickupWithReceipt(60, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Acknowledge(first.ID, first.Receipt); err != ErrMessageNotFound {
		t.Fatalf("stale ack: %v", err)
	}
	if err := q.Acknowledge(next.ID, next.Receipt); err != nil {
		t.Fatal(err)
	}
	check("jobs.", "jobs.z")
}

func BenchmarkListAvailableQueues(b *testing.B) {
	m := NewManager()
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
		m.ListAvailableQueues("jobs.")
	}
}
