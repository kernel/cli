//go:build unix

package browserview

import (
	"errors"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// shmPayloadDir returns the directory backing POSIX shared memory objects, or ""
// when objects cannot be created through the filesystem. Only Linux exposes
// shm_open names as files (under /dev/shm).
func shmPayloadDir() string {
	const dir = "/dev/shm"
	if runtime.GOOS != "linux" {
		return ""
	}
	var st unix.Stat_t
	if err := unix.Stat(dir, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return ""
	}
	if unix.Access(dir, unix.W_OK|unix.X_OK) != nil {
		return ""
	}
	return dir
}

// waitReadable blocks until fd has input or timeout elapses, without consuming
// anything. select is used because poll does not support tty devices on macOS.
func waitReadable(fd uintptr, timeout time.Duration) (bool, error) {
	if fd >= unix.FD_SETSIZE {
		return false, errors.New("file descriptor out of range for select")
	}
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining < 0 {
			remaining = 0
		}
		var set unix.FdSet
		set.Set(int(fd))
		tv := unix.NsecToTimeval(remaining.Nanoseconds())
		n, err := unix.Select(int(fd)+1, &set, nil, nil, &tv)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false, err
		}
		return n > 0, nil
	}
}
