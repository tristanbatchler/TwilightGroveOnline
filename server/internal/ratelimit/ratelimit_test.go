package ratelimit

import (
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := New(2, time.Minute)
	l.now = func() time.Time { return now }

	l.Record("a")
	if !l.Allowed("a") {
		t.Fatal("one event of two should be allowed")
	}
	l.Record("a")
	if l.Allowed("a") {
		t.Fatal("the limit was reached, should be blocked")
	}
	if !l.Allowed("b") {
		t.Fatal("other keys should not be affected")
	}

	now = now.Add(time.Minute)
	if !l.Allowed("a") {
		t.Fatal("should be allowed again after the window")
	}
	l.Record("b")
	if len(l.entries) != 1 {
		t.Fatalf("expired keys should be forgotten, have %d entries", len(l.entries))
	}
}
