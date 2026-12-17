//go:build !linux

package daemon

import "net"

// checkPeer is a no-op off Linux: the 0600 socket in a 0700 directory
// already restricts access to the owning user.
func checkPeer(*net.UnixConn) error { return nil }
