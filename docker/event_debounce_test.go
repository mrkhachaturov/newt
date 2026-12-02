package docker

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newTestMonitor builds an EventMonitor without a Docker client: listFn is
// faked and the worker is driven through notify().
func newTestMonitor(t *testing.T, listDelay time.Duration, debounce, debounceMax time.Duration) (*EventMonitor, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var sends, maxInFlight atomic.Int32
	var inFlight atomic.Int32
	em := &EventMonitor{
		ctx:         ctx,
		cancel:      cancel,
		trigger:     make(chan struct{}, 1),
		debounce:    debounce,
		debounceMax: debounceMax,
		listFn: func() ([]Container, error) {
			n := inFlight.Add(1)
			for {
				m := maxInFlight.Load()
				if n <= m || maxInFlight.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(listDelay)
			inFlight.Add(-1)
			return nil, nil
		},
		callback: func([]Container) { sends.Add(1) },
	}
	go em.runWorker()
	return em, &sends, &maxInFlight
}

func TestEventBurstYieldsSingleSend(t *testing.T) {
	em, sends, maxInFlight := newTestMonitor(t, 20*time.Millisecond, 50*time.Millisecond, time.Second)

	// A stack deploy: many service/container events from several goroutines.
	var wg sync.WaitGroup
	for g := 0; g < 5; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				em.notify()
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()

	time.Sleep(300 * time.Millisecond)
	if got := sends.Load(); got != 1 {
		t.Fatalf("burst of 100 events produced %d sends, want 1", got)
	}
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("max concurrent list+send = %d, want 1", got)
	}
}

func TestEventDuringSendIsNotLost(t *testing.T) {
	em, sends, maxInFlight := newTestMonitor(t, 200*time.Millisecond, 30*time.Millisecond, time.Second)

	em.notify()
	// Wait until the first send is in progress, then signal another change.
	time.Sleep(100 * time.Millisecond)
	em.notify()

	time.Sleep(600 * time.Millisecond)
	if got := sends.Load(); got != 2 {
		t.Fatalf("got %d sends, want 2 (initial + change seen during send)", got)
	}
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("max concurrent list+send = %d, want 1", got)
	}
}

func TestContinuousEventsCappedByMaxWait(t *testing.T) {
	em, sends, _ := newTestMonitor(t, 0, 50*time.Millisecond, 150*time.Millisecond)

	// Events every 10ms never leave a 50ms quiet gap; maxWait must still fire.
	stop := time.After(400 * time.Millisecond)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
loop:
	for {
		select {
		case <-stop:
			break loop
		case <-tick.C:
			em.notify()
		}
	}
	if got := sends.Load(); got < 1 {
		t.Fatalf("continuous events produced no send within maxWait")
	}
}

func TestWorkerStopsOnCancel(t *testing.T) {
	em, sends, _ := newTestMonitor(t, 0, 50*time.Millisecond, time.Second)
	em.notify()
	em.cancel()
	time.Sleep(150 * time.Millisecond)
	if got := sends.Load(); got != 0 {
		t.Fatalf("got %d sends after cancel during debounce, want 0", got)
	}
}

// newt/socket/fetch arrives during registration, before Start has launched
// the worker; the request must wait in the trigger and still be served.
func TestRequestSyncBeforeStartIsServed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var sends atomic.Int32
	em := &EventMonitor{
		ctx:         ctx,
		cancel:      cancel,
		trigger:     make(chan struct{}, 1),
		debounce:    30 * time.Millisecond,
		debounceMax: time.Second,
		listFn:      func() ([]Container, error) { return nil, nil },
		callback:    func([]Container) { sends.Add(1) },
	}

	em.RequestSync()
	em.RequestSync()
	time.Sleep(50 * time.Millisecond)
	if got := sends.Load(); got != 0 {
		t.Fatalf("got %d sends before the worker started, want 0", got)
	}

	go em.runWorker()
	time.Sleep(200 * time.Millisecond)
	if got := sends.Load(); got != 1 {
		t.Fatalf("got %d sends after start, want 1", got)
	}
}
