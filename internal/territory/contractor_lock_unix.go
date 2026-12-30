//go:build !windows

package territory

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

func lockFileExclusive(ctx context.Context, f *os.File) error {
	fd := int(f.Fd())
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
