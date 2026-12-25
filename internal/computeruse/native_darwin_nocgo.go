//go:build darwin && !cgo

package computeruse

import (
	"context"
	"errors"
)

func (Native) Act(_ context.Context, _ Action) (Result, error) {
	return Result{}, errors.New("macOS input adapter requires CGO; rebuild with CGO_ENABLED=1")
}
