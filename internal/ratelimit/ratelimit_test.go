package ratelimit

import (
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := New(60, 3) // one a second, burst of three
	l.now = func() time.Time { return now }
	steps := []struct {
		advance time.Duration
		key     string
		want    bool
	}{
		{0, "a", true},
		{0, "a", true},
		{0, "a", true},
		{0, "a", false}, // burst spent
		{0, "b", true},  // per key
		{500 * time.Millisecond, "a", false},
		{500 * time.Millisecond, "a", true}, // one token refilled
		{0, "a", false},
		{time.Hour, "a", true}, // refill caps at the burst
		{0, "a", true},
		{0, "a", true},
		{0, "a", false},
	}
	for i, st := range steps {
		now = now.Add(st.advance)
		if got := l.Allow(st.key); got != st.want {
			t.Fatalf("step %d (%s): Allow = %v, want %v", i, st.key, got, st.want)
		}
	}
}

func TestSweepForgetsIdleKeys(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := New(60, 3)
	l.now = func() time.Time { return now }
	for _, k := range []string{"a", "b", "c"} {
		l.Allow(k)
	}
	now = now.Add(time.Hour)
	l.Allow("d")
	if n := l.Len(); n != 1 {
		t.Fatalf("%d keys kept after an idle hour, want 1", n)
	}
}
