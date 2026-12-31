// Package files holds blobs too large for a queue message. Messages carry the ID.
package files

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var ErrNotFound = errors.New("file not found")

const tempPrefix = ".put-"

// Each file starts with its hex SHA-256, so readers can detect disk corruption.
const checksumSize = sha256.Size * 2

// IDs become file names. Anything else could reach outside the directory.
var validID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// Store keeps blobs outside the queue database, so large writes never hold
// its single writer lock and deleting a blob returns the disk space.
type Store struct {
	dir  string
	sync bool
}

func Open(dir string, syncWrites bool) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, sync: syncWrites}, nil
}

// Put saves data under a new ID. The caller has already verified checksum.
func (s *Store) Put(checksum string, data []byte) (string, error) {
	if len(checksum) != checksumSize {
		return "", errors.New("invalid checksum length")
	}
	temp, err := os.CreateTemp(s.dir, tempPrefix)
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	_, err = temp.WriteString(checksum)
	if err == nil {
		_, err = temp.Write(data)
	}
	if err == nil && s.sync {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return "", err
	}
	id := rand.Text()
	if err := os.Rename(temp.Name(), filepath.Join(s.dir, id)); err != nil {
		return "", err
	}
	if s.sync {
		if err := syncDir(s.dir); err != nil {
			return "", err
		}
	}
	return id, nil
}

// Get does not consume the file, so a redelivered message can fetch it again.
func (s *Store) Get(id string) (checksum string, data []byte, err error) {
	if !validID.MatchString(id) {
		return "", nil, ErrNotFound
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, err
	}
	if len(raw) < checksumSize {
		return "", nil, errors.New("truncated file")
	}
	return string(raw[:checksumSize]), raw[checksumSize:], nil
}

func (s *Store) Delete(id string) error {
	if !validID.MatchString(id) {
		return ErrNotFound
	}
	err := os.Remove(filepath.Join(s.dir, id))
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	return err
}

// Expire removes files stored before cutoff, including interrupted puts.
func (s *Store) Expire(cutoff time.Time) (int, error) {
	removed := 0
	var failures error
	err := s.each(func(name string, info fs.FileInfo) {
		if !info.ModTime().Before(cutoff) {
			return
		}
		err := os.Remove(filepath.Join(s.dir, name))
		if err == nil {
			removed++
		} else if !errors.Is(err, fs.ErrNotExist) {
			failures = errors.Join(failures, err)
		}
	})
	return removed, errors.Join(err, failures)
}

// Usage reports the number of files and the disk space they occupy.
func (s *Store) Usage() (count int, bytes int64, err error) {
	err = s.each(func(_ string, info fs.FileInfo) {
		count++
		bytes += info.Size()
	})
	return count, bytes, err
}

func (s *Store) each(visit func(string, fs.FileInfo)) error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !validID.MatchString(entry.Name()) && !strings.HasPrefix(entry.Name(), tempPrefix) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		visit(entry.Name(), info)
	}
	return nil
}

// StartExpiry deletes files older than ttl now and then every interval.
func (s *Store) StartExpiry(ttl, interval time.Duration) {
	expire := func() {
		removed, err := s.Expire(time.Now().Add(-ttl))
		if err != nil {
			log.Printf("File expiry failed; will retry: %v", err)
		}
		if removed > 0 {
			log.Printf("Expired %d files", removed)
		}
	}
	go func() {
		expire()
		for range time.Tick(interval) {
			expire()
		}
	}()
}

func Checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(handle.Sync(), handle.Close())
}
