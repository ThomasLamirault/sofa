package orchestrator

import (
	"container/heap"
	"context"
	"sync"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

type PriorityScheduler struct {
	mu      sync.Mutex
	columns map[string]*columnQueue
	seq     uint64
}

func NewPriorityScheduler() *PriorityScheduler {
	return &PriorityScheduler{
		columns: make(map[string]*columnQueue),
	}
}

func (s *PriorityScheduler) Acquire(
	ctx context.Context,
	columnKey string,
	maxConcurrency int,
	priority board.Priority,
	enteredAt time.Time,
) (func(), error) {
	if maxConcurrency < 1 {
		maxConcurrency = 1
	}

	s.mu.Lock()
	q, ok := s.columns[columnKey]
	if !ok {
		q = &columnQueue{maxConcurrency: maxConcurrency}
		s.columns[columnKey] = q
	} else {
		q.maxConcurrency = maxConcurrency
	}

	if q.active < q.maxConcurrency && len(q.waiters) == 0 {
		q.active++
		s.mu.Unlock()
		return s.makeRelease(columnKey), nil
	}

	s.seq++
	w := &waiter{
		priorityRank: priorityRank(priority),
		enteredAt:    enteredAt,
		seq:          s.seq,
		grantCh:      make(chan struct{}),
		index:        -1,
	}
	heap.Push(&q.waiters, w)
	s.mu.Unlock()

	select {
	case <-w.grantCh:
		return s.makeRelease(columnKey), nil
	case <-ctx.Done():
		s.mu.Lock()
		if w.index >= 0 {
			heap.Remove(&q.waiters, w.index)
			s.mu.Unlock()
			return nil, ctx.Err()
		}
		// Granted concurrently with cancellation: immediately release the slot.
		s.mu.Unlock()
		s.releaseSlot(columnKey)
		return nil, ctx.Err()
	}
}

func (s *PriorityScheduler) makeRelease(columnKey string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			s.releaseSlot(columnKey)
		})
	}
}

func (s *PriorityScheduler) releaseSlot(columnKey string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	q, ok := s.columns[columnKey]
	if !ok {
		return
	}
	if q.active > 0 {
		q.active--
	}
	for q.active < q.maxConcurrency && len(q.waiters) > 0 {
		next := heap.Pop(&q.waiters).(*waiter)
		q.active++
		close(next.grantCh)
	}
}

func priorityRank(p board.Priority) int {
	switch p {
	case board.PriorityHigh:
		return 0
	case board.PriorityMedium:
		return 1
	default:
		return 2
	}
}

type columnQueue struct {
	maxConcurrency int
	active         int
	waiters        waiterHeap
}

type waiter struct {
	priorityRank int
	enteredAt    time.Time
	seq          uint64
	grantCh      chan struct{}
	index        int
}

type waiterHeap []*waiter

func (h waiterHeap) Len() int { return len(h) }

func (h waiterHeap) Less(i, j int) bool {
	if h[i].priorityRank != h[j].priorityRank {
		return h[i].priorityRank < h[j].priorityRank
	}
	if !h[i].enteredAt.Equal(h[j].enteredAt) {
		return h[i].enteredAt.Before(h[j].enteredAt)
	}
	return h[i].seq < h[j].seq
}

func (h waiterHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *waiterHeap) Push(x any) {
	w := x.(*waiter)
	w.index = len(*h)
	*h = append(*h, w)
}

func (h *waiterHeap) Pop() any {
	old := *h
	n := len(old)
	w := old[n-1]
	w.index = -1
	*h = old[:n-1]
	return w
}
