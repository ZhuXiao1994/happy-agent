//go:build !windows && !darwin && !linux

package notify

import (
	"context"
	"errors"
)

func sendOS(_ context.Context, _ Event, _ Settings) (string, error) {
	return "", errors.New("os notifications unsupported on this platform")
}
