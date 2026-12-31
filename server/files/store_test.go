package files

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func put(t *testing.T, store *Store, data []byte) string {
	t.Helper()
	id, err := store.Put(Checksum(data), data)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFilesSurviveReopenUntilDeleted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "queues.db.files")
	for _, data := range [][]byte{{}, []byte("binary\x00\xff")} {
		id := put(t, open(t, dir), data)
		store := open(t, dir)
		for range 2 {
			checksum, got, err := store.Get(id)
			if err != nil || !bytes.Equal(got, data) || checksum != Checksum(data) {
				t.Fatalf("Get = %q %q %v", checksum, got, err)
			}
		}
		if err := store.Delete(id); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Get(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get after delete: %v", err)
		}
		if err := store.Delete(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("repeated delete: %v", err)
		}
	}
}

func TestFilesArePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "files")
	id := put(t, open(t, dir), []byte("secret"))
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, id): 0o600} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: %v %v", path, info, err)
		}
	}
}

func TestIDsCannotLeaveTheDirectory(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "queues.db")
	if err := os.WriteFile(outside, bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	store := open(t, filepath.Join(root, "files"))
	for _, id := range []string{"", ".", "../queues.db", outside, tempPrefix + "1"} {
		if _, _, err := store.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q): %v", id, err)
		}
		if err := store.Delete(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Delete(%q): %v", id, err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal(err)
	}
}

func TestExpireRemovesOnlyOldStoreFiles(t *testing.T) {
	dir := t.TempDir()
	store := open(t, dir)
	oldID := put(t, store, []byte("old"))
	newID := put(t, store, []byte("new"))
	interrupted := filepath.Join(dir, tempPrefix+"1")
	unrelated := filepath.Join(dir, "notes.txt")
	for _, path := range []string{interrupted, unrelated} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for _, path := range []string{filepath.Join(dir, oldID), interrupted, unrelated} {
		if err := os.Chtimes(path, now, now.Add(-2*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if removed, err := store.Expire(now.Add(-time.Hour)); err != nil || removed != 2 {
		t.Fatalf("Expire = %d, %v", removed, err)
	}
	if _, _, err := store.Get(oldID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired file: %v", err)
	}
	if _, _, err := store.Get(newID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal(err)
	}
	if count, size, err := store.Usage(); count != 1 || size != checksumSize+3 || err != nil {
		t.Fatalf("Usage = %d %d %v", count, size, err)
	}
}

func TestFailedPutLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	store := open(t, dir)
	if _, err := store.Put("short", []byte("data")); err == nil {
		t.Fatal("accepted an invalid checksum")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("left %v, %v", entries, err)
	}
}
