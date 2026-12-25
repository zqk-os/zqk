package scheduler

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestNotificationDisplay_StdoutIsTerminalAtomicRaceFree(t *testing.T) {
	previous := stdoutIsTerminal.Swap(false)
	t.Cleanup(func() { stdoutIsTerminal.Store(previous) })

	display := NewNotificationDisplay(nil).(*NotificationDisplay)
	notif := JobNotification{
		JobID:     "SCH-RACE-1",
		JobType:   "timer",
		Category:  "maintenance",
		Event:     notificationEventCompleted,
		Priority:  PriorityMedium,
		Title:     "concurrent tty check",
		Message:   "race free",
		Duration:  time.Second,
		Timestamp: time.Now(),
	}

	// Negative boundaries: nil receiver, nil notification, and non-TTY mode must not panic.
	var nilDisplay *NotificationDisplay
	nilDisplay.DisplayTerminalNotification(&notif)
	display.DisplayTerminalNotification(nil)
	display.DisplayTerminalNotification(&notif)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	const workers = 8
	const iterations = 100

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		workerID := w
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_notification_tty_race", fmt.Sprintf("worker-%d", workerID)).
			WithContext(ctx).
			StartSimple(func() {
				defer wg.Done()
				for i := 0; i < iterations; i++ {
					if ctx.Err() != nil {
						return
					}
					stdoutIsTerminal.Store((workerID+i)%2 == 0)
					display.DisplayTerminalNotification(&notif)
					display.DisplayTerminalNotification(nil)
				}
			})
	}
	wg.Wait()
}
