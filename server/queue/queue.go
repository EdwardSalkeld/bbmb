package queue

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	ErrQueueEmpty      = errors.New("queue is empty")
	ErrMessageNotFound = errors.New("message not found")
)

type Queue struct {
	db       *bolt.DB
	name     string
	messages []*Message
	// Only leased messages are candidates for the periodic timeout scan.
	leased map[*Message]struct{}
	// Discovery and metrics can read this without waiting for disk writes.
	available atomic.Int64
	mu        sync.Mutex
	cond      *sync.Cond
}

func NewQueue(name string) *Queue {
	q := &Queue{
		name:     name,
		messages: make([]*Message, 0),
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *Queue) Add(msg *Message) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db != nil {
		if err := q.storeMessage(msg); err != nil {
			return err
		}
	}
	q.appendMessage(msg)
	q.cond.Broadcast()
	return nil
}

func (q *Queue) appendMessage(msg *Message) {
	q.messages = append(q.messages, msg)
	switch msg.State {
	case StateAvailable:
		q.available.Add(1)
	case StatePickedUp:
		q.trackLease(msg)
	}
}

func (q *Queue) trackLease(msg *Message) {
	if q.leased == nil {
		q.leased = make(map[*Message]struct{})
	}
	q.leased[msg] = struct{}{}
}

func (q *Queue) PickupWithReceipt(timeoutSeconds, waitSeconds int) (*Message, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if msg, err := q.pickupAvailableLocked(timeoutSeconds); err != ErrQueueEmpty {
		return msg, err
	}

	if waitSeconds <= 0 {
		return nil, ErrQueueEmpty
	}

	deadline := time.Now().Add(time.Duration(waitSeconds) * time.Second)

	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, ErrQueueEmpty
		}

		timer := time.AfterFunc(remaining, func() {
			q.mu.Lock()
			q.cond.Broadcast()
			q.mu.Unlock()
		})
		q.cond.Wait()
		timer.Stop()

		if msg, err := q.pickupAvailableLocked(timeoutSeconds); err != ErrQueueEmpty {
			return msg, err
		}
	}
}

func (q *Queue) Acknowledge(id, receipt string) error {
	if receipt == "" {
		return ErrMessageNotFound
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	for i, msg := range q.messages {
		if msg.ID == id {
			if msg.Receipt != receipt {
				return ErrMessageNotFound
			}
			if msg.State != StatePickedUp || !time.Now().Before(msg.TimeoutAt) {
				return ErrMessageNotFound
			}
			if q.db != nil {
				if err := q.removeMessage(msg); err != nil {
					return err
				}
			}
			q.messages = slices.Delete(q.messages, i, i+1)
			delete(q.leased, msg)
			return nil
		}
	}

	return ErrMessageNotFound
}

func (q *Queue) RequeueTimedOut() int {
	q.mu.Lock()
	defer q.mu.Unlock()

	if len(q.leased) == 0 {
		return 0
	}

	count := 0
	now := time.Now()

	for msg := range q.leased {
		if now.After(msg.TimeoutAt) {
			msg.State = StateAvailable
			delete(q.leased, msg)
			count++
		}
	}

	if count > 0 {
		q.available.Add(int64(count))
		q.cond.Broadcast()
	}

	return count
}

func (q *Queue) Size() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.messages)
}

func (q *Queue) AvailableCount() int {
	return int(q.available.Load())
}

func (q *Queue) Name() string {
	return q.name
}

func (q *Queue) pickupAvailableLocked(timeoutSeconds int) (*Message, error) {
	for _, msg := range q.messages {
		if msg.State == StateAvailable {
			receipt, err := generateGUID()
			if err != nil {
				return nil, err
			}
			deadline := time.Now().Add(time.Duration(timeoutSeconds) * time.Second)
			if q.db != nil {
				if err := q.storeLease(msg, deadline, receipt); err != nil {
					return nil, err
				}
			}
			msg.State = StatePickedUp
			q.available.Add(-1)
			msg.TimeoutAt = deadline
			msg.Receipt = receipt
			q.trackLease(msg)
			// Redelivery must never change a receipt already handed to another worker.
			delivery := *msg
			return &delivery, nil
		}
	}
	return nil, ErrQueueEmpty
}
