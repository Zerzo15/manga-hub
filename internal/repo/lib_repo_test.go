package repo

import (
	"path/filepath"
	"sync"
	"testing"

	"database/sql"

	_ "modernc.org/sqlite"
)

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := InitBackendSchema(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestLibraryDuplicateIsRejected(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()
	r := NewLibraryRepo(db)
	if _, err := r.Create(1, 5, "reading"); err != nil {
		t.Fatal(err)
	}
	_, err := r.Create(1, 5, "reading")
	if !IsDuplicate(err) {
		t.Fatalf("expected duplicate error, got %v", err)
	}
}

func TestLibraryPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.db")
	db := openDB(t, path)
	r := NewLibraryRepo(db)
	if _, err := r.Create(1, 7, "reading"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpdateProgress(1, 7, 12); err != nil {
		t.Fatal(err)
	}
	db.Close() // "backend stops"

	db2 := openDB(t, path) // "backend restarts"
	defer db2.Close()
	items, err := NewLibraryRepo(db2).GetLibrary(1)
	if err != nil || len(items) != 1 || items[0].CurrentChapter != 12 || items[0].Version != 2 {
		t.Fatalf("state lost after restart: %+v err=%v", items, err)
	}
}

func TestConcurrentProgressUpdatesKeepVersionMonotonic(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()
	db.SetMaxOpenConns(1)
	r := NewLibraryRepo(db)
	if _, err := r.Create(1, 1, "reading"); err != nil {
		t.Fatal(err)
	}

	const n = 20
	versions := make(chan int, n)
	var wg sync.WaitGroup
	for i := 1; i <= n; i++ {
		wg.Add(1)
		go func(ch int) {
			defer wg.Done()
			v, err := r.UpdateProgress(1, 1, ch)
			if err != nil {
				t.Error(err)
				return
			}
			versions <- v
		}(i)
	}
	wg.Wait()
	close(versions)

	seen := map[int]bool{}
	for v := range versions {
		if seen[v] {
			t.Fatalf("duplicate version %d", v)
		}
		seen[v] = true
	}
	if len(seen) != n {
		t.Fatalf("expected %d distinct versions, got %d", n, len(seen))
	}
}

func TestUpdateProgressWithStatus(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()
	r := NewLibraryRepo(db)
	if _, err := r.Create(1, 3, "reading"); err != nil {
		t.Fatal(err)
	}

	v, status, err := r.UpdateProgressWithStatus(1, 3, 50, "completed")
	if err != nil {
		t.Fatal(err)
	}
	if v != 2 || status != "completed" {
		t.Fatalf("expected version=2 status=completed, got version=%d status=%q", v, status)
	}

	// Empty status preserves existing status.
	v, status, err = r.UpdateProgressWithStatus(1, 3, 51, "")
	if err != nil {
		t.Fatal(err)
	}
	if v != 3 || status != "completed" {
		t.Fatalf("expected version=3 status=completed preserved, got version=%d status=%q", v, status)
	}

	items, err := r.GetLibrary(1)
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 library item, got %+v err=%v", items, err)
	}
	if items[0].CurrentChapter != 51 || items[0].Status != "completed" || items[0].Version != 3 {
		t.Fatalf("unexpected persisted item: %+v", items[0])
	}
}
