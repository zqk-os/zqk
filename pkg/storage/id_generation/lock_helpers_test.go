package id_generation

import (
	"sync"
	"testing"
)

type trackingLocker struct {
	mu      sync.Mutex
	locks   int
	unlocks int
}

func (l *trackingLocker) Lock() {
	l.mu.Lock()
	l.locks++
}

func (l *trackingLocker) Unlock() {
	l.unlocks++
	l.mu.Unlock()
}

func TestRunInLockLogged(t *testing.T) {
	cases := []struct {
		name     string
		lockName string
	}{
		{name: "acquires_executes_and_releases_lock", lockName: "test_lock"},
		{name: "handles_empty_lock_name", lockName: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			locker := &trackingLocker{}
			called := false
			runInLockLogged(locker, tc.lockName, func() {
				called = true
			})
			if !called {
				t.Fatal("expected callback to be invoked")
			}
			if locker.locks != 1 || locker.unlocks != 1 {
				t.Fatalf("locks=%d unlocks=%d, want 1 and 1", locker.locks, locker.unlocks)
			}
		})
	}
}

func TestRunInRLockLogged(t *testing.T) {
	cases := []struct {
		name     string
		lockName string
	}{
		{name: "acquires_executes_and_releases_rlock", lockName: "test_rlock"},
		{name: "handles_empty_lock_name", lockName: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rw sync.RWMutex
			called := false
			runInRLockLogged(&rw, tc.lockName, func() {
				called = true
			})
			if !called {
				t.Fatal("expected callback to be invoked")
			}
			if !rw.TryLock() {
				t.Fatal("expected RWMutex to be unlocked after runInRLockLogged")
			}
			rw.Unlock()
		})
	}
}
