package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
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

const (
	extentLast    = 0x1
	extentUnknown = 0x2
	extentShared  = 0x2000
	extentInline  = 0x200
)

type extent struct {
	logical, physical, length uint64
	flags                     uint32
}

// The extents of path, from FS_IOC_FIEMAP: struct fiemap is 32 bytes, each extent 56.
func extents(path string) ([]extent, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	const (
		fsIocFiemap = 0xC020660B
		flagSync    = 0x1
		maxExtents  = 32
	)
	buf := make([]byte, 32+56*maxExtents)
	ne := binary.NativeEndian
	var out []extent
	var start uint64
	for {
		ne.PutUint64(buf[0:], start)
		ne.PutUint64(buf[8:], ^uint64(0)-start)
		ne.PutUint32(buf[16:], flagSync)
		ne.PutUint32(buf[20:], 0)
		ne.PutUint32(buf[24:], maxExtents)
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), fsIocFiemap, uintptr(unsafe.Pointer(&buf[0])))
		if errno != 0 {
			return nil, false
		}
		n := int(ne.Uint32(buf[20:]))
		if n == 0 {
			return out, true
		}
		for i := range n {
			ext := buf[32+56*i:]
			e := extent{ne.Uint64(ext[0:]), ne.Uint64(ext[8:]), ne.Uint64(ext[16:]), ne.Uint32(ext[40:])}
			out = append(out, e)
			if e.flags&extentLast != 0 {
				return out, true
			}
			start = e.logical + e.length
		}
	}
}

// Bytes of path not in shared extents. Shared means shared with anything, a snapshot included.
func privateSize(path string) (int64, bool) {
	exts, ok := extents(path)
	if !ok {
		return 0, false
	}
	var private int64
	for _, e := range exts {
		if e.flags&extentShared == 0 {
			private += int64(e.length)
		}
	}
	return private, true
}

// Where path's data sits on disk: files with the same key share it, unlike files that are each only shared
// with a btrfs snapshot. The key is "" when unknown. shareable is false for btrfs inline data, which lives in
// metadata and stays a private copy however often it is cloned.
func dataKey(path string) (key string, shareable bool) {
	exts, ok := extents(path)
	if !ok {
		return "", true
	}
	var b strings.Builder
	for _, e := range exts {
		if e.flags&extentInline != 0 {
			return "", false
		}
		if e.flags&extentUnknown != 0 {
			return "", true
		}
		fmt.Fprintf(&b, "%d:%d+%d,", e.logical, e.physical, e.length)
	}
	return b.String(), true
}
