//go:build darwin

package attach

import (
	"syscall"
	"unsafe"
)

// termState is a saved terminal state.
type termState struct {
	termios syscall.Termios
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	// The ioctl ABI requires a raw pointer; this is the standard Go pattern.
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// getTermios reads the current terminal attributes.
func getTermios(fd uintptr) (syscall.Termios, error) {
	var t syscall.Termios
	err := ioctl(fd, syscall.TIOCGETA, unsafe.Pointer(&t))
	return t, err
}

// makeRaw switches the terminal to raw mode and returns the previous state.
func makeRaw(fd uintptr) (*termState, error) {
	old, err := getTermios(fd)
	if err != nil {
		return nil, err
	}
	raw := old
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if err := ioctl(fd, syscall.TIOCSETA, unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	return &termState{termios: old}, nil
}

// restore puts the terminal back to a saved state.
func restore(fd uintptr, st *termState) error {
	return ioctl(fd, syscall.TIOCSETA, unsafe.Pointer(&st.termios))
}
