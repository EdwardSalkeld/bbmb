package queue

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queues.db")
	open := func() *Manager {
		m, err := OpenManager(path, true)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := open()
	for _, name := range []string{"", "jobs"} {
		if err := m.EnsureQueue(name); err != nil {
			t.Fatal(err)
		}
	}
	q, _ := m.GetQueue("jobs")
	for _, content := range []string{"first\xff", "deleted", "last"} {
		msg, err := NewMessage(content, "checksum")
		if err != nil {
			t.Fatal(err)
		}
		if err := q.Add(msg); err != nil {
			t.Fatal(err)
		}
	}
	first, err := q.PickupWithReceipt(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := q.PickupWithReceipt(60, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Acknowledge(deleted.ID, deleted.Receipt); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = open()
	defer m.Close()
	if _, ok := m.GetQueue(""); !ok {
		t.Fatal("missing empty queue")
	}
	q, ok := m.GetQueue("jobs")
	if !ok || q.Size() != 2 {
		t.Fatal("unexpected recovered queue")
	}
	got, err := q.PickupWithReceipt(60, 0)
	if err != nil || got.ID != first.ID || got.Content != "first\xff" || got.Checksum != "checksum" {
		t.Fatalf("expired lease: %v %v", got, err)
	}
	got, err = q.PickupWithReceipt(60, 0)
	if err != nil || got.Content != "last" {
		t.Fatalf("FIFO: %v %v", got, err)
	}
}

func TestWriteFailureLeavesQueueUnchanged(t *testing.T) {
	m, err := OpenManager(filepath.Join(t.TempDir(), "queues.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureQueue("jobs"); err != nil {
		t.Fatal(err)
	}
	q, _ := m.GetQueue("jobs")
	msg, _ := NewMessage("first", "checksum")
	if err := q.Add(msg); err != nil {
		t.Fatal(err)
	}
	delivery, err := q.PickupWithReceipt(60, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := NewMessage("other", "checksum")
	if err := q.Add(other); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if m.EnsureQueue("other") == nil || q.Add(msg) == nil || q.Acknowledge(msg.ID, delivery.Receipt) == nil {
		t.Fatal("write succeeded with closed database")
	}
	if _, err := q.PickupWithReceipt(30, 0); err == nil {
		t.Fatal("pickup succeeded with closed database")
	}
	if m.QueueCount() != 1 || q.Size() != 2 || q.AvailableCount() != 1 {
		t.Fatal("failed write changed queue state")
	}
}

func TestInvalidDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queues.db")
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if m, err := OpenManager(path, false); err == nil {
		m.Close()
		t.Fatal("opened corrupt database")
	}
}
