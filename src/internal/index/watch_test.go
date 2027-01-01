package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatcher_DetectsNewAndRemovedFiles(t *testing.T) {
	libDir := t.TempDir()
	db := openTestDB(t)
	if err := db.Scan([]string{libDir}, nil); err != nil {
		t.Fatal(err)
	}

	w, err := NewWatcher(context.Background(), []string{libDir}, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	bookPath := filepath.Join(libDir, "new.epub")
	writeTestEpub(t, bookPath, "New Book", "Author")

	waitFor(t, 5*time.Second, func() bool {
		n, _ := db.Count(Filter{})
		return n == 1
	}, "book to appear in index after create")

	if err := os.Remove(bookPath); err != nil {
		t.Fatal(err)
	}

	waitFor(t, 5*time.Second, func() bool {
		n, _ := db.Count(Filter{})
		return n == 0
	}, "book to disappear from index after delete")
}

func TestNewWatcher_StopsWhenContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewWatcher(ctx, []string{t.TempDir()}, openTestDB(t), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("NewWatcher() error = %v, want context.Canceled", err)
	}
}

func TestWatcherRenamePreservesBookID(t *testing.T) {
	root := t.TempDir()
	db := openTestDB(t)
	oldPath := filepath.Join(root, "old.epub")
	writeTestEpub(t, oldPath, "Watched Book", "Author")
	if err := db.Scan([]string{root}, nil); err != nil {
		t.Fatal(err)
	}
	books, err := db.List(SortTitle, false, 1, 10, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	id := books[0].ID
	ctx, cancel := context.WithCancel(context.Background())
	w, err := NewWatcher(ctx, []string{root}, db, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	if err := os.Rename(oldPath, filepath.Join(root, "new.epub")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool {
		book, err := db.Get(id)
		return err == nil && book != nil && book.FilePath == "new.epub"
	}, "renamed book to retain its original ID")
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}
