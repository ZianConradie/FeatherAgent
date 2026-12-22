package featherbrowser

import (
	"context"
	"errors"
	"reflect"
	"sync"
)

// BatchItem preserves each input's result or structured error in input order.
type BatchItem[T any] struct {
	Result *T     `json:"result,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

// BatchProgress describes completed items, including failures.
type BatchProgress struct {
	Completed int `json:"completed"`
	Total     int `json:"total"`
}

// BatchOptions controls bounded concurrency. Progress is optional, serialized,
// and called after each item finishes. It should return promptly.
type BatchOptions struct {
	Workers  int
	Progress func(BatchProgress)
}

// Batch executes up to 32 items concurrently. Cancellation is recorded per
// item, and already completed results remain available.
func Batch[I, O any](ctx context.Context, inputs []I, opts BatchOptions, fn func(context.Context, I) (O, error)) ([]BatchItem[O], error) {
	if err := validateContext(ctx); err != nil {
		return nil, err
	}
	if len(inputs) == 0 || len(inputs) > 32 || opts.Workers < 0 || opts.Workers > 8 || fn == nil {
		return nil, NewError("INVALID_ARGUMENT", "batch requires 1–32 items and 0–8 workers", false, nil)
	}
	workers := opts.Workers
	if workers == 0 {
		workers = 4
	}
	workers = min(workers, len(inputs))
	out := make([]BatchItem[O], len(inputs))
	indices := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	completed := 0
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range indices {
				var value O
				err := ctx.Err()
				if err == nil {
					value, err = callBatchItem(ctx, inputs[i], fn)
				}
				if err != nil {
					var apiErr *Error
					if !errors.As(err, &apiErr) {
						switch {
						case errors.Is(err, context.Canceled):
							apiErr = NewError("CANCELED", err.Error(), false, err)
						case errors.Is(err, context.DeadlineExceeded):
							apiErr = NewError("TIMEOUT", err.Error(), true, err)
						default:
							apiErr = NewError("INTERNAL_ERROR", err.Error(), false, err)
						}
					}
					out[i].Error = apiErr
					// Go operations may return useful partial data together with an error.
					if !reflect.ValueOf(&value).Elem().IsZero() {
						out[i].Result = &value
					}
				} else {
					out[i].Result = &value
				}
				mu.Lock()
				completed++
				if opts.Progress != nil {
					opts.Progress(BatchProgress{Completed: completed, Total: len(inputs)})
				}
				mu.Unlock()
			}
		}()
	}
	for i := range inputs {
		indices <- i
	}
	close(indices)
	wg.Wait()
	return out, nil
}

// Isolate a failing callback without exposing panic values to other items.
func callBatchItem[I, O any](ctx context.Context, input I, fn func(context.Context, I) (O, error)) (value O, err error) {
	defer func() {
		if recover() != nil {
			err = NewError("INTERNAL_ERROR", "batch item panicked", false, nil)
		}
	}()
	return fn(ctx, input)
}
