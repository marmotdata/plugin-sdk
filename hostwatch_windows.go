package pluginsdk

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

const canWatchPipes = true

// filePipeLocalInformation is FILE_PIPE_LOCAL_INFORMATION from ntifs.h.
type filePipeLocalInformation struct {
	NamedPipeType, NamedPipeConfiguration, MaximumInstances, CurrentInstances uint32
	InboundQuota, ReadDataAvailable, OutboundQuota, WriteQuotaAvailable       uint32
	NamedPipeState, NamedPipeEnd                                              uint32
}

const (
	filePipeLocalInformationClass = 24
	filePipeDisconnectedState     = 1
	filePipeClosingState          = 4
)

var ntQueryInformationFile = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationFile")

// pipeHasNoReader reports whether every read end of the pipe f writes to is closed. It asks for the pipe's state, because the documented alternative is a write, and even an empty one reaches the host.
func pipeHasNoReader(f *os.File) bool {
	conn, err := f.SyscallConn()
	if err != nil || ntQueryInformationFile.Find() != nil {
		return false
	}
	gone := false
	err = conn.Control(func(fd uintptr) {
		var status windows.IO_STATUS_BLOCK
		var info filePipeLocalInformation
		result, _, _ := ntQueryInformationFile.Call(fd, uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), filePipeLocalInformationClass) //nolint:gosec // G103: the call takes pointers to its results
		gone = result == 0 && (info.NamedPipeState == filePipeClosingState || info.NamedPipeState == filePipeDisconnectedState)
	})
	return err == nil && gone
}
