package queue

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
)

// OpenManager restores the in-memory queues before accepting connections.
func OpenManager(path string, syncWrites bool) (*Manager, error) {
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second, NoSync: !syncWrites})
	if err != nil {
		return nil, err
	}
	m := NewManager()
	m.db = db
	err = db.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(key []byte, b *bolt.Bucket) error {
			name := b.Get([]byte("name"))
			if name == nil || !bytes.Equal(key, queueKey(string(name))) {
				return fmt.Errorf("invalid BBMB queue bucket")
			}
			q := NewQueue(string(name))
			q.db = db
			m.queues[q.name] = q
			return q.restore(b)
		})
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return m, nil
}

func (m *Manager) Close() error {
	if m.db == nil {
		return nil
	}
	return m.db.Close()
}

// Queue names can be empty or exceed bbolt's key length limit.
func queueKey(name string) []byte {
	sum := sha256.Sum256([]byte(name))
	return sum[:]
}

func (q *Queue) create() error {
	return q.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket(queueKey(q.name))
		if err != nil {
			return err
		}
		return b.Put([]byte("name"), []byte(q.name))
	})
}

// Big-endian sequence keys sort in FIFO order. Separate lease records
// let pickup update a deadline without rewriting a large payload.
func messageKey(seq uint64) []byte {
	return binary.BigEndian.AppendUint64([]byte{'m'}, seq)
}

func leaseKey(seq uint64) []byte {
	return binary.BigEndian.AppendUint64([]byte{'l'}, seq)
}

func receiptKey(seq uint64) []byte {
	return binary.BigEndian.AppendUint64([]byte{'r'}, seq)
}

func (q *Queue) restore(b *bolt.Bucket) error {
	now := time.Now()
	c := b.Cursor()
	for k, v := c.Seek([]byte{'m'}); k != nil && k[0] == 'm'; k, v = c.Next() {
		if len(k) != 9 {
			return fmt.Errorf("invalid message key")
		}
		var msg Message
		if err := gob.NewDecoder(bytes.NewReader(v)).Decode(&msg); err != nil {
			return err
		}
		msg.seq = binary.BigEndian.Uint64(k[1:])
		msg.Receipt = string(b.Get(receiptKey(msg.seq)))
		if lease := b.Get(leaseKey(msg.seq)); lease != nil {
			if err := msg.TimeoutAt.UnmarshalBinary(lease); err != nil {
				return err
			}
			if msg.TimeoutAt.After(now) {
				msg.State = StatePickedUp
			}
		}
		q.messages = append(q.messages, &msg)
	}
	return nil
}

func (q *Queue) storeMessage(msg *Message) error {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(msg); err != nil {
		return err
	}
	return q.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(queueKey(q.name))
		seq, err := b.NextSequence()
		if err != nil {
			return err
		}
		msg.seq = seq
		return b.Put(messageKey(seq), buf.Bytes())
	})
}

func (q *Queue) storeLease(msg *Message, deadline time.Time, receipt string) error {
	data, err := deadline.MarshalBinary()
	if err != nil {
		return err
	}
	return q.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(queueKey(q.name))
		if err := b.Put(leaseKey(msg.seq), data); err != nil {
			return err
		}
		if receipt != "" {
			return b.Put(receiptKey(msg.seq), []byte(receipt))
		}
		if msg.Receipt != "" {
			return b.Delete(receiptKey(msg.seq))
		}
		return nil
	})
}

func (q *Queue) removeMessage(msg *Message) error {
	return q.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(queueKey(q.name))
		if err := b.Delete(leaseKey(msg.seq)); err != nil {
			return err
		}
		if msg.Receipt != "" {
			if err := b.Delete(receiptKey(msg.seq)); err != nil {
				return err
			}
		}
		return b.Delete(messageKey(msg.seq))
	})
}
