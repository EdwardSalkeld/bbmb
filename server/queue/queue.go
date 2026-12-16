package queue

import (
	"errors"
	"slices"
	"sync"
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
	mu       sync.Mutex
	cond     *sync.Cond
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
	q.messages = append(q.messages, msg)
	q.cond.Broadcast()
	return nil
}

func (q *Queue) Pickup(timeoutSeconds int) (*Message, error) {
	return q.PickupWithWait(timeoutSeconds, 0)
}

func (q *Queue) PickupWithWait(timeoutSeconds int, waitSeconds int) (*Message, error) {
	return q.pickup(timeoutSeconds, waitSeconds, false)
}

func (q *Queue) PickupWithReceipt(timeoutSeconds, waitSeconds int) (*Message, error) {
	return q.pickup(timeoutSeconds, waitSeconds, true)
}

func (q *Queue) pickup(timeoutSeconds, waitSeconds int, withReceipt bool) (*Message, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if msg, err := q.pickupAvailableLocked(timeoutSeconds, withReceipt); err != ErrQueueEmpty {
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

		if msg, err := q.pickupAvailableLocked(timeoutSeconds, withReceipt); err != ErrQueueEmpty {
			return msg, err
		}
	}
}

func (q *Queue) Delete(id string) error {
	return q.remove(id, "")
}

func (q *Queue) Acknowledge(id, receipt string) error {
	if receipt == "" {
		return ErrMessageNotFound
	}
	return q.remove(id, receipt)
}

func (q *Queue) remove(id, receipt string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	for i, msg := range q.messages {
		if msg.ID == id {
			if msg.Receipt != receipt {
				return ErrMessageNotFound
			}
			if receipt != "" && (msg.State != StatePickedUp || !time.Now().Before(msg.TimeoutAt)) {
				return ErrMessageNotFound
			}
			if q.db != nil {
				if err := q.removeMessage(msg); err != nil {
					return err
				}
			}
			q.messages = slices.Delete(q.messages, i, i+1)
			return nil
		}
	}

	return ErrMessageNotFound
}

func (q *Queue) RequeueTimedOut() int {
	q.mu.Lock()
	defer q.mu.Unlock()

	count := 0
	now := time.Now()

	for _, msg := range q.messages {
		if msg.State == StatePickedUp && now.After(msg.TimeoutAt) {
			msg.State = StateAvailable
			count++
		}
	}

	if count > 0 {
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
	q.mu.Lock()
	defer q.mu.Unlock()

	count := 0
	for _, msg := range q.messages {
		if msg.State == StateAvailable {
			count++
		}
	}
	return count
}

func (q *Queue) Name() string {
	return q.name
}

func (q *Queue) pickupAvailableLocked(timeoutSeconds int, withReceipt bool) (*Message, error) {
	for _, msg := range q.messages {
		if msg.State == StateAvailable {
			var receipt string
			if withReceipt {
				var err error
				receipt, err = generateGUID()
				if err != nil {
					return nil, err
				}
			}
			deadline := time.Now().Add(time.Duration(timeoutSeconds) * time.Second)
			if q.db != nil {
				if err := q.storeLease(msg, deadline, receipt); err != nil {
					return nil, err
				}
			}
			msg.State = StatePickedUp
			msg.TimeoutAt = deadline
			msg.Receipt = receipt
			// Redelivery must never change a receipt already handed to another worker.
			delivery := *msg
			return &delivery, nil
		}
	}
	return nil, ErrQueueEmpty
}
