//go:build !unix

package browserview

import (
	"errors"
	"time"
)

func shmPayloadDir() string {
	return ""
}

func waitReadable(uintptr, time.Duration) (bool, error) {
	return false, errors.ErrUnsupported
}
