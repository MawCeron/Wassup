package main

import (
	"testing"
	"time"
)

func TestUndecryptedKeepsTheFirstTime(t *testing.T) {
	var u undecrypted
	if _, ok := u.take("g", "1"); ok {
		t.Fatal("took a time that was never remembered")
	}
	sent := time.Unix(1000, 0)
	u.remember("g", "1", sent)
	if _, ok := u.take("g", "2"); ok {
		t.Fatal("another message got the time")
	}
	if got, ok := u.take("g", "1"); !ok || !got.Equal(sent) {
		t.Fatalf("take = %v, %v; want %v", got, ok, sent)
	}
	if _, ok := u.take("g", "1"); ok {
		t.Fatal("the time was kept after being taken")
	}
}
