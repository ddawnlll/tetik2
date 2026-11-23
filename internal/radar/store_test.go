package radar

import (
	"context"
	"testing"
)

func TestTwoScansPromoteAndAppendEvents(t *testing.T) {
	store, err := OpenMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	candidate := *Evaluate(ptr(hotSnapshot()))
	ctx := context.Background()
	first, err := store.RecordScan(ctx, 1_000, []Candidate{candidate}, WatchTTLMS, ReadyTTLMS)
	if err != nil {
		t.Fatal(err)
	}
	if first[0].To != StateDiscovered {
		t.Fatalf("first = %+v", first)
	}
	second, err := store.RecordScan(ctx, 2_000, []Candidate{candidate}, WatchTTLMS, ReadyTTLMS)
	if err != nil {
		t.Fatal(err)
	}
	if second[0].To != StateReady {
		t.Fatalf("second = %+v", second)
	}
	if count, _ := store.TableCount(ctx, "candidates"); count != 1 {
		t.Fatalf("candidates = %d", count)
	}
	if count, _ := store.TableCount(ctx, "events"); count < 2 {
		t.Fatalf("events = %d", count)
	}
	active, err := store.Active(ctx)
	if err != nil || len(active) != 1 {
		t.Fatalf("active = %+v err=%v", active, err)
	}
}

func TestTTLExpiresUntriggeredCandidate(t *testing.T) {
	store, err := OpenMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	candidate := *Evaluate(ptr(hotSnapshot()))
	if _, err := store.RecordScan(ctx, 1_000, []Candidate{candidate}, WatchTTLMS, ReadyTTLMS); err != nil {
		t.Fatal(err)
	}
	expired, err := store.Expire(ctx, 1_000+WatchTTLMS+1)
	if err != nil || len(expired) != 1 {
		t.Fatalf("expired = %+v err=%v", expired, err)
	}
	active, _ := store.Active(ctx)
	if len(active) != 0 {
		t.Fatalf("active = %+v", active)
	}
}

func TestReadyCandidateIsNotDowngraded(t *testing.T) {
	store, err := OpenMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	candidate := *Evaluate(ptr(hotSnapshot()))
	if _, err := store.RecordScan(ctx, 1_000, []Candidate{candidate}, WatchTTLMS, ReadyTTLMS); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordScan(ctx, 2_000, []Candidate{candidate}, WatchTTLMS, ReadyTTLMS); err != nil {
		t.Fatal(err)
	}
	weaker := candidate
	weaker.State = StateWatching
	if _, err := store.RecordScan(ctx, 3_000, []Candidate{weaker}, WatchTTLMS, ReadyTTLMS); err != nil {
		t.Fatal(err)
	}
	active, _ := store.Active(ctx)
	if len(active) != 1 || active[0].State != StateReady {
		t.Fatalf("active = %+v", active)
	}
}
