//go:build linux || darwin

package pluginsdk

import (
	"os"

	"golang.org/x/sys/unix"
)

const canWatchPipes = true

// pipeHasNoReader reports whether every read end of the pipe f writes to is closed. Linux says so with POLLERR and macOS with POLLHUP, and macOS only looks when the caller asks about writing. It never blocks and writes nothing.
func pipeHasNoReader(f *os.File) bool {
	conn, err := f.SyscallConn()
	if err != nil {
		return false
	}
	gone := false
	err = conn.Control(func(fd uintptr) {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}} //nolint:gosec // G115: a file descriptor
		n, err := unix.Poll(fds, 0)
		gone = err == nil && n == 1 && fds[0].Revents&unix.POLLNVAL == 0 && fds[0].Revents&(unix.POLLERR|unix.POLLHUP) != 0
	})
	return err == nil && gone
}
