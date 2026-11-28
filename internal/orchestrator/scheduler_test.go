package orchestrator_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/orchestrator"
)

func TestPrioritySchedulerOrdersHighMediumLowFIFOAndIsNonPreemptive(t *testing.T) {
	sched := orchestrator.NewPriorityScheduler()
	ctx := context.Background()

	// 1. A Low ticket acquires the single slot for column "implement" (max_concurrency=1)
	releaseFirst, err := sched.Acquire(ctx, "col-implement", 1, board.PriorityLow, time.Unix(100, 0))
	if err != nil {
		t.Fatalf("acquire first low ticket: %v", err)
	}

	// 2. Enqueue 3 waiting tickets: Medium (t=101), High (t=102), High (t=103)
	var mu sync.Mutex
	var order []string

	startWaiter := func(name string, prio board.Priority, enteredAt time.Time) chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			rel, err := sched.Acquire(ctx, "col-implement", 1, prio, enteredAt)
			if err != nil {
				t.Errorf("waiter %s failed: %v", name, err)
				return
			}
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			rel()
		}()
		return done
	}

	wMed := startWaiter("med-1", board.PriorityMedium, time.Unix(101, 0))
	time.Sleep(15 * time.Millisecond)
	wHigh2 := startWaiter("high-late", board.PriorityHigh, time.Unix(103, 0))
	time.Sleep(15 * time.Millisecond)
	wHigh1 := startWaiter("high-early", board.PriorityHigh, time.Unix(102, 0))
	time.Sleep(25 * time.Millisecond)

	// Non-preemptive check: none of the waiters should have started while first Low holds the slot
	mu.Lock()
	startedWhileHeld := len(order)
	mu.Unlock()
	if startedWhileHeld != 0 {
		t.Fatalf("expected 0 waiters started while Low holds slot, got %d (%v)", startedWhileHeld, order)
	}

	// Release the first Low ticket -> waiters must execute in exact order: high-early, high-late, med-1
	releaseFirst()
	<-wHigh1
	<-wHigh2
	<-wMed

	want := []string{"high-early", "high-late", "med-1"}
	if len(order) != len(want) {
		t.Fatalf("expected %v, got %v", want, order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order mismatch at %d: got %v, want %v", i, order, want)
		}
	}
}

func TestPrioritySchedulerRespectsCancellationWhileQueued(t *testing.T) {
	sched := orchestrator.NewPriorityScheduler()
	release, err := sched.Acquire(context.Background(), "col-design", 1, board.PriorityHigh, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	_, err = sched.Acquire(ctx, "col-design", 1, board.PriorityLow, time.Unix(2, 0))
	if err == nil {
		t.Fatalf("expected context deadline error while queued")
	}
}
