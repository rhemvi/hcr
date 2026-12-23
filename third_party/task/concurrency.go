package task

import "context"

func (e *Executor) acquireConcurrencyLimit(ctx context.Context) (func(), error) {
	if e.concurrencySemaphore == nil {
		return emptyFunc, ctx.Err()
	}
	select {
	case e.concurrencySemaphore <- struct{}{}:
		return func() {
			<-e.concurrencySemaphore
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (e *Executor) releaseConcurrencyLimit() func() {
	if e.concurrencySemaphore == nil {
		return emptyFunc
	}

	<-e.concurrencySemaphore
	return func() {
		e.concurrencySemaphore <- struct{}{}
	}
}

func emptyFunc() {}
