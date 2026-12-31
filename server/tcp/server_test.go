package tcp

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/edsalkeld/bbmb/server/files"
	"github.com/edsalkeld/bbmb/server/metrics"
	"github.com/edsalkeld/bbmb/server/protocol"
	"github.com/edsalkeld/bbmb/server/queue"
)

func TestHandlePickupMessageWaitZeroIsNonBlocking(t *testing.T) {
	s, _ := newTestServer(t)
	payload := encodePickupPayload("q", 30, 0, true)

	start := time.Now()
	resp := s.handlePickupMessage(payload)
	elapsed := time.Since(start)

	if got := protocol.StatusCode(resp[0]); got != protocol.StatusEmptyQueue {
		t.Fatalf("expected empty queue status, got %d", got)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("expected non-blocking response, took %v", elapsed)
	}
}

func TestHandlePickupMessageWaitBlocksAndWakesOnAdd(t *testing.T) {
	s, manager := newTestServer(t)
	manager.EnsureQueue("q")
	q, _ := manager.GetQueue("q")

	result := make(chan []byte, 1)
	start := time.Now()
	go func() {
		result <- s.handlePickupMessage(encodePickupPayload("q", 30, 2, true))
	}()

	time.Sleep(100 * time.Millisecond)
	msg, _ := queue.NewMessage("hello", "check")
	q.Add(msg)

	resp := <-result
	elapsed := time.Since(start)

	if got := protocol.StatusCode(resp[0]); got != protocol.StatusOK {
		t.Fatalf("expected success status, got %d", got)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("expected pickup to wait before wakeup, took %v", elapsed)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("expected pickup to wake before wait timeout, took %v", elapsed)
	}
}

func TestHandlePickupMessageWithoutWait(t *testing.T) {
	s, manager := newTestServer(t)
	manager.EnsureQueue("q")
	q, _ := manager.GetQueue("q")
	msg, _ := queue.NewMessage("hello", "check")
	q.Add(msg)

	resp := s.handlePickupMessage(encodePickupPayload("q", 30, 0, false))
	if got := protocol.StatusCode(resp[0]); got != protocol.StatusOK {
		t.Fatalf("expected success status, got %d", got)
	}
}

func TestFileCommands(t *testing.T) {
	s, _ := newTestServer(t)
	str := func(value string) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(len(value))), value...)
	}
	data := "binary\x00\xff"
	put := s.handlePutFile(append(str(files.Checksum([]byte(data))), data...))
	if protocol.StatusCode(put[0]) != protocol.StatusOK {
		t.Fatalf("put: %v", put)
	}
	id := put[1:]
	want := append([]byte{byte(protocol.StatusOK)}, str(files.Checksum([]byte(data)))...)
	if got := s.handleGetFile(id); !bytes.Equal(got, append(want, data...)) {
		t.Fatalf("get: %q", got)
	}
	for _, tt := range []struct {
		name string
		got  []byte
		want protocol.StatusCode
	}{
		{"wrong checksum", s.handlePutFile(append(str("wrong"), data...)), protocol.StatusInvalidChecksum},
		{"malformed put", s.handlePutFile([]byte{1}), protocol.StatusInternalError},
		{"malformed get", s.handleGetFile(append(id, 0)), protocol.StatusInternalError},
		{"malformed delete", s.handleDeleteFile(nil), protocol.StatusInternalError},
		{"path traversal", s.handleGetFile(str("../queues.db")), protocol.StatusNotFound},
		{"delete", s.handleDeleteFile(id), protocol.StatusOK},
		{"repeated delete", s.handleDeleteFile(id), protocol.StatusNotFound},
		{"get deleted", s.handleGetFile(id), protocol.StatusNotFound},
	} {
		if !bytes.Equal(tt.got, []byte{byte(tt.want)}) {
			t.Errorf("%s: got %v, want %d", tt.name, tt.got, tt.want)
		}
	}
}

func newTestServer(t *testing.T) (*Server, *queue.Manager) {
	t.Helper()
	manager := queue.NewManager()
	store, err := files.Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	collector := metrics.NewCollector(manager, store)
	return NewServer("127.0.0.1:0", manager, store, collector), manager
}

func encodePickupPayload(queueName string, timeoutSeconds int, waitSeconds int, includeWait bool) []byte {
	name := []byte(queueName)
	buf := make([]byte, 4+len(name)+4)
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(name)))
	copy(buf[4:4+len(name)], name)
	binary.BigEndian.PutUint32(buf[4+len(name):], uint32(timeoutSeconds))
	if !includeWait {
		return buf
	}

	waitBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(waitBuf, uint32(waitSeconds))
	return append(buf, waitBuf...)
}

func TestLongPollMissingQueueReturnsImmediately(t *testing.T) {
	s, manager := newTestServer(t)
	start := time.Now()
	resp := s.handlePickupMessage(encodePickupPayload("missing", 30, 2, true))
	if protocol.StatusCode(resp[0]) != protocol.StatusEmptyQueue || time.Since(start) >= time.Second {
		t.Fatal("expected immediate empty response for missing queue")
	}
	if _, exists := manager.GetQueue("missing"); exists {
		t.Fatal("pickup created a queue")
	}
}
