// Package singleinstance is the session-scoped tray guard shared with the
// Python edition: CreateMutexW on the same name (tray.py MUTEX_NAME),
// acquired before binding or mutating any state. The OS releases the mutex
// when the holding process exits, so a crashed Bridge never locks out the
// next launch.
package singleinstance

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// MutexName must stay byte-identical to src/socks_http_bridge/tray.py.
const MutexName = `Local\SocksHttpBridgeTray`

// errorAlreadyExists is Win32 ERROR_ALREADY_EXISTS (tray.py pins 183).
const errorAlreadyExists syscall.Errno = 183

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	createMutexW = kernel32.NewProc("CreateMutexW")
	closeHandle  = kernel32.NewProc("CloseHandle")
)

// Acquire reports whether this process is the first tray instance.
// Contention is ok=false with err nil; an outright CreateMutexW failure
// returns a non-nil err so the visible message stays accurate. The
// returned release closes the handle (menu Exit); the handle must be kept
// alive until then. BRIDGE_MUTEX_NAME is the test seam Python also exposes.
func Acquire() (release func(), ok bool, err error) {
	name := os.Getenv("BRIDGE_MUTEX_NAME")
	if name == "" {
		name = MutexName
	}
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, err
	}
	h, _, callErr := createMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if callErr == errorAlreadyExists {
		if h != 0 {
			closeHandle.Call(h)
		}
		return nil, false, nil
	}
	if h == 0 {
		return nil, false, fmt.Errorf("CreateMutexW failed: %w", callErr)
	}
	return func() { closeHandle.Call(h) }, true, nil
}
