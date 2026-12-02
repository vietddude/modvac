package main

import (
	"encoding/binary"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

func cloneFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
	if err != nil {
		return err
	}
	err = unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// Bytes of path not in shared extents, from FS_IOC_FIEMAP: struct fiemap is 32 bytes, each extent 56.
func privateSize(path string) (int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	const (
		fsIocFiemap  = 0xC020660B
		flagSync     = 0x1
		extentLast   = 0x1
		extentShared = 0x2000
		maxExtents   = 32
	)
	buf := make([]byte, 32+56*maxExtents)
	ne := binary.NativeEndian
	var private int64
	var start uint64
	for {
		ne.PutUint64(buf[0:], start)
		ne.PutUint64(buf[8:], ^uint64(0)-start)
		ne.PutUint32(buf[16:], flagSync)
		ne.PutUint32(buf[20:], 0)
		ne.PutUint32(buf[24:], maxExtents)
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), fsIocFiemap, uintptr(unsafe.Pointer(&buf[0])))
		if errno != 0 {
			return 0, false
		}
		n := int(ne.Uint32(buf[20:]))
		if n == 0 {
			return private, true
		}
		for i := range n {
			ext := buf[32+56*i:]
			length := ne.Uint64(ext[16:])
			flags := ne.Uint32(ext[40:])
			if flags&extentShared == 0 {
				private += int64(length)
			}
			if flags&extentLast != 0 {
				return private, true
			}
			start = ne.Uint64(ext[0:]) + length
		}
	}
}
