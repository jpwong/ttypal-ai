package ringbuf

import (
	"bytes"
	"math/rand"
	"testing"
)

func mustSnapshot(t *testing.T, r *Ring, from, to uint64) string {
	t.Helper()
	got, err := r.Snapshot(from, to)
	if err != nil {
		t.Fatalf("Snapshot(%d,%d): %v", from, to, err)
	}
	return string(got)
}

func TestWriteAndSnapshot(t *testing.T) {
	r := New(16, "boot-1")
	r.Write([]byte("hello"))

	st := r.Stats()
	if st.BootID != "boot-1" || st.OldestSeq != 0 || st.NextSeq != 5 || st.LostBytes != 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if got := mustSnapshot(t, r, 0, 5); got != "hello" {
		t.Fatalf("snapshot = %q", got)
	}
}

func TestOverflowDropsOldest(t *testing.T) {
	r := New(4, "b")
	r.Write([]byte("abcdef")) // keeps "cdef"

	st := r.Stats()
	if st.OldestSeq != 2 || st.NextSeq != 6 || st.LostBytes != 2 || st.Buffered != 4 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if got := mustSnapshot(t, r, 2, 6); got != "cdef" {
		t.Fatalf("snapshot = %q", got)
	}
	if _, err := r.Snapshot(1, 6); err == nil {
		t.Fatal("want ErrOutOfRange for evicted byte")
	}
}

func TestWriteLargerThanBuffer(t *testing.T) {
	r := New(4, "b")
	r.Write([]byte("abcdefgh")) // keeps "efgh"

	st := r.Stats()
	if st.OldestSeq != 4 || st.NextSeq != 8 || st.LostBytes != 4 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if got := mustSnapshot(t, r, 4, 8); got != "efgh" {
		t.Fatalf("snapshot = %q", got)
	}
}

func TestExactFillThenPartialOverwrite(t *testing.T) {
	r := New(4, "b")
	r.Write([]byte("abcd"))
	r.Write([]byte("ef"))

	if got := mustSnapshot(t, r, 2, 6); got != "cdef" {
		t.Fatalf("snapshot = %q", got)
	}
	if got := mustSnapshot(t, r, 4, 6); got != "ef" {
		t.Fatalf("tail snapshot = %q", got)
	}
}

func TestZeroSizedRing(t *testing.T) {
	r := New(0, "b")
	r.Write([]byte("abc"))
	st := r.Stats()
	if st.OldestSeq != 3 || st.NextSeq != 3 || st.LostBytes != 3 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if _, err := r.Snapshot(3, 3); err != nil {
		t.Fatalf("empty snapshot at head: %v", err)
	}
}

func TestPlanReplay(t *testing.T) {
	r := New(4, "b")
	r.Write([]byte("abcdef")) // oldest=2 next=6

	cases := []struct {
		name     string
		fromSeq  uint64
		lastN    uint64
		maxBytes int
		wantFrom uint64
		wantTo   uint64
		wantGap  bool
	}{
		{"from inside", 3, 0, 0, 3, 6, false},
		{"from oldest", 2, 0, 0, 2, 6, false},
		{"from head", 6, 0, 0, 6, 6, false},
		{"from future", 7, 0, 0, 2, 6, true},
		{"from evicted", 0, 0, 0, 2, 6, true},
		{"last_n", 0, 2, 0, 4, 6, false},
		{"last_n larger than history", 0, 100, 0, 2, 6, false},
		{"last_n capped", 0, 3, 2, 4, 6, false},
		{"from capped", 2, 0, 2, 4, 6, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := r.PlanReplay(tc.fromSeq, tc.lastN, tc.maxBytes)
			if plan.From != tc.wantFrom || plan.To != tc.wantTo || plan.Gap != tc.wantGap {
				t.Fatalf("got %+v want from=%d to=%d gap=%v", plan, tc.wantFrom, tc.wantTo, tc.wantGap)
			}
		})
	}
}

func TestPlanReplayEmptyRing(t *testing.T) {
	r := New(8, "b")
	plan := r.PlanReplay(5, 0, 0)
	if plan.From != 0 || plan.To != 0 || !plan.Gap {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

func TestRandomWritesMatchModel(t *testing.T) {
	const capacity = 17
	rng := rand.New(rand.NewSource(1))
	r := New(capacity, "b")

	var all []byte
	for i := 0; i < 500; i++ {
		p := make([]byte, rng.Intn(23))
		for j := range p {
			p[j] = byte(rng.Intn(256))
		}
		all = append(all, p...)
		r.Write(p)

		total := uint64(len(all))
		wantOldest := uint64(0)
		if len(all) > capacity {
			wantOldest = total - capacity
		}
		st := r.Stats()
		if st.OldestSeq != wantOldest || st.NextSeq != total {
			t.Fatalf("iter %d: oldest=%d next=%d want oldest=%d next=%d",
				i, st.OldestSeq, st.NextSeq, wantOldest, total)
		}
		if st.LostBytes != wantOldest {
			t.Fatalf("iter %d: lost=%d want %d", i, st.LostBytes, wantOldest)
		}
		got, err := r.Snapshot(wantOldest, total)
		if err != nil {
			t.Fatalf("iter %d: snapshot: %v", i, err)
		}
		if want := all[len(all)-int(total-wantOldest):]; !bytes.Equal(got, want) {
			t.Fatalf("iter %d: history mismatch", i)
		}
	}
}
