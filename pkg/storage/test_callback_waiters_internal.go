//go:build !production

package storage

import "github.com/zqk-os/zqk/pkg/storagetesting"

type callbackWaiter = storagetesting.CallbackWaiter

type eventCollector = storagetesting.EventCollector

func newCallbackWaiter() *callbackWaiter {
	return storagetesting.NewCallbackWaiter()
}

func newEventCollector() *eventCollector {
	return storagetesting.NewEventCollector()
}
