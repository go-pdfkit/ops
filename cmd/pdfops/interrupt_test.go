package main

import (
	stdcontext "context"
	"os"
	"testing"
	"time"
)

// The first interrupt cancels the run and gives the signals back to the
// default handler, so a second one ends the process: signal.NotifyContext
// would otherwise keep swallowing them for as long as the run takes to stop.
func TestFirstInterruptReleasesTheSignals(t *testing.T) {
	old := notifyContext
	t.Cleanup(func() { notifyContext = old })
	stopped := make(chan struct{}, 4)
	var cancelFirst stdcontext.CancelFunc
	notifyContext = func(parent stdcontext.Context, sig ...os.Signal) (stdcontext.Context, stdcontext.CancelFunc) {
		ctx, cancel := stdcontext.WithCancel(parent)
		cancelFirst = cancel
		return ctx, func() { cancel(); stopped <- struct{}{} }
	}
	ctx, stop := interruptContext()
	defer stop()
	select {
	case <-stopped:
		t.Fatal("the signals were released before any interrupt")
	default:
	}
	cancelFirst() // the first interrupt
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("the first interrupt did not release the signals, so a second could not end the process")
	}
	if ctx.Err() == nil {
		t.Error("the context was not cancelled")
	}
}
