package feed

import (
	"strconv"
	"sync"
	"testing"
)

func TestRingKeeps500(t *testing.T) {
	r := NewRing()
	for i := 0; i < 600; i++ {
		r.Emit(Event{UID: "u", Note: strconv.Itoa(i), Type: "done"})
	}
	got := r.Recent(1000)
	if len(got) != 500 {
		t.Fatalf("len = %d, want 500", len(got))
	}
	if got[0].Note != "599" || got[499].Note != "100" {
		t.Fatalf("order wrong: first %s last %s", got[0].Note, got[499].Note)
	}
	if len(r.Recent(3)) != 3 || r.Recent(0) != nil && len(r.Recent(0)) != 0 {
		t.Fatal("Recent(n) bound wrong")
	}
}

func TestForUID(t *testing.T) {
	r := NewRing()
	for i := 0; i < 10; i++ {
		uid := "a"
		if i%2 == 1 {
			uid = "b"
		}
		r.Emit(Event{UID: uid, Note: strconv.Itoa(i)})
	}
	got := r.ForUID("b", 3)
	if len(got) != 3 || got[0].Note != "9" || got[1].Note != "7" || got[2].Note != "5" {
		t.Fatalf("ForUID = %+v", got)
	}
	if len(r.ForUID("zzz", 5)) != 0 {
		t.Fatal("unknown uid should be empty")
	}
}

func TestFanoutAndConcurrency(t *testing.T) {
	a, b := NewRing(), NewRing()
	f := Fanout{a, b}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); f.Emit(Event{UID: "x"}) }()
	}
	wg.Wait()
	if len(a.Recent(100)) != 20 || len(b.Recent(100)) != 20 {
		t.Fatal("fanout missed events")
	}
}
