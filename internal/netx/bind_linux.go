package netx

import "syscall"

// bindToDevice pins the socket fd to link (SO_BINDTODEVICE, socket(7)).
func bindToDevice(fd int, link string) error {
	return syscall.SetsockoptString(fd, syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, link)
}
