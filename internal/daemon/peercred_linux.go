//go:build linux

package daemon

import (
	"fmt"
	"net"
	"os"
	"syscall"
)

// checkPeer rejects connections from other users. The socket is already
// 0600 in a 0700 directory; this is defense in depth.
func checkPeer(conn *net.UnixConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var checkErr error
	if err := raw.Control(func(fd uintptr) {
		cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if err != nil {
			checkErr = err
			return
		}
		if int(cred.Uid) != os.Getuid() {
			checkErr = fmt.Errorf("daemon: connection from uid %d rejected", cred.Uid)
		}
	}); err != nil {
		return err
	}
	return checkErr
}
