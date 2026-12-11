package gofiledialog

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	fynetest "fyne.io/fyne/v2/test"
)

// stubBackgroundList replaces background listings for one test. Each call
// blocks until a result is sent on the returned channel for that dir.
func stubBackgroundList(t *testing.T) map[string]chan error {
	t.Helper()
	release := map[string]chan error{}
	orig := backgroundListDir
	backgroundListDir = func(dir string, _ bool, _ func(FileEntry) bool) ([]FileEntry, error) {
		if err := <-release[dir]; err != nil {
			return nil, err
		}
		return []FileEntry{{Name: "x.txt", Path: filepath.Join(dir, "x.txt")}}, nil
	}
	t.Cleanup(func() { backgroundListDir = orig })
	return release
}

func asyncTestBrowser(t *testing.T) *Browser {
	t.Helper()
	fynetest.NewTempApp(t)
	b, err := newBrowser(t.TempDir(), nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAsyncNavigateShowsOverlayThenApplies(t *testing.T) {
	b := asyncTestBrowser(t)
	release := stubBackgroundList(t)
	target := filepath.Join(t.TempDir(), "slow")
	release[target] = make(chan error)

	if err := b.NavigateTo(target); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "loading overlay", b.Loading)
	if b.CurrentDir() == target {
		t.Fatal("directory changed before the listing finished")
	}
	release[target] <- nil
	waitFor(t, "listing applied", func() bool { return b.CurrentDir() == target })
	if b.Loading() || len(b.entries) != 1 || !b.CanGoBack() {
		t.Fatalf("loading=%v entries=%d canGoBack=%v", b.Loading(), len(b.entries), b.CanGoBack())
	}
}

func TestAsyncNavigateCancelKeepsCurrentFolder(t *testing.T) {
	b := asyncTestBrowser(t)
	start := b.CurrentDir()
	release := stubBackgroundList(t)
	target := filepath.Join(t.TempDir(), "slow")
	release[target] = make(chan error)

	_ = b.NavigateTo(target)
	waitFor(t, "loading overlay", b.Loading)
	b.CancelLoading()
	if b.Loading() {
		t.Fatal("overlay still shown after cancel")
	}
	release[target] <- nil
	time.Sleep(50 * time.Millisecond)
	if b.CurrentDir() != start || b.CanGoBack() {
		t.Fatalf("canceled load was applied: dir=%q", b.CurrentDir())
	}
}

func TestAsyncNewerNavigationWins(t *testing.T) {
	b := asyncTestBrowser(t)
	release := stubBackgroundList(t)
	slow, fast := filepath.Join(t.TempDir(), "slow"), filepath.Join(t.TempDir(), "fast")
	release[slow] = make(chan error)
	release[fast] = make(chan error, 1)
	release[fast] <- nil

	_ = b.NavigateTo(slow)
	_ = b.NavigateTo(fast)
	waitFor(t, "fast listing", func() bool { return b.CurrentDir() == fast })
	release[slow] <- nil
	time.Sleep(50 * time.Millisecond)
	if b.CurrentDir() != fast {
		t.Fatalf("stale load replaced newer one: dir=%q", b.CurrentDir())
	}
}

func TestAsyncNavigateErrorReported(t *testing.T) {
	b := asyncTestBrowser(t)
	start := b.CurrentDir()
	release := stubBackgroundList(t)
	target := filepath.Join(t.TempDir(), "offline")
	release[target] = make(chan error, 1)
	release[target] <- errors.New("network path not found")

	got := make(chan error, 1)
	b.OnError = func(err error) { got <- err }
	if err := b.NavigateTo(target); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-got:
		if err.Error() != "network path not found" {
			t.Fatalf("OnError got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OnError not called")
	}
	if b.CurrentDir() != start || b.Loading() {
		t.Fatalf("dir=%q loading=%v after failed load", b.CurrentDir(), b.Loading())
	}
}

func TestSyncBrowserStillReturnsErrors(t *testing.T) {
	fynetest.NewTempApp(t)
	b, err := NewBrowser(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.NavigateTo(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("NavigateTo missing dir = %v, want not-exist error", err)
	}
}
