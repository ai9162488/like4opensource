package vault

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// fakeRename fails with err the first fails times, then renames for real.
func fakeRename(t *testing.T, fails int, err error) *int {
	t.Helper()
	calls := 0
	oldRename, oldSleep := renameFile, renameSleep
	renameFile = func(from, to string) error {
		calls++
		if calls <= fails {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
		}
		return os.Rename(from, to)
	}
	renameSleep = func(time.Duration) {}
	t.Cleanup(func() { renameFile, renameSleep = oldRename, oldSleep })
	return &calls
}

func TestWriteRetriesBusyRename(t *testing.T) {
	for _, code := range []syscall.Errno{5, 32, 33} {
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		calls := fakeRename(t, 9, code)
		if err := s.SaveSettings(DefaultSettings()); err != nil {
			t.Fatalf("errno %d: save after 9 busy renames: %v", code, err)
		}
		if *calls != 10 {
			t.Fatalf("errno %d: %d rename calls, want 10", code, *calls)
		}
		s.Close()
	}
}

func TestWriteGivesUpAfterTenBusyRenames(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	calls := fakeRename(t, 100, syscall.Errno(32))
	err = s.SaveSettings(DefaultSettings())
	if err == nil || *calls != 10 {
		t.Fatalf("err %v after %d calls, want an error after 10", err, *calls)
	}
	if _, serr := os.Stat(s.dir + "/settings.json.tmp"); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("temp file left behind: %v", serr)
	}
}

func TestWriteDoesNotRetryOtherErrors(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	calls := fakeRename(t, 100, syscall.Errno(3)) // path not found
	if err := s.SaveSettings(DefaultSettings()); err == nil || *calls != 1 {
		t.Fatalf("err %v after %d calls, want one call", err, *calls)
	}
}
