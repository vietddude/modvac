package main

import (
	"encoding/binary"
	"unsafe"

	"golang.org/x/sys/unix"
)

func cloneFile(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}

// Bytes of path not shared with any clone: getattrlist(ATTR_CMNEXT_PRIVATESIZE), not wrapped by x/sys.
func privateSize(path string) (int64, bool) {
	p, err := unix.BytePtrFromString(path)
	if err != nil {
		return 0, false
	}
	const (
		privSize    = 0x8  // ATTR_CMNEXT_PRIVATESIZE
		noFollow    = 0x1  // FSOPT_NOFOLLOW
		cmnExtended = 0x20 // FSOPT_ATTR_CMN_EXTENDED
	)
	// struct attrlist: {u16 bitmapcount=5, u16 reserved}, common, vol, dir, file, fork
	attrs := [6]uint32{5, 0, 0, 0, 0, privSize}
	var buf [16]byte
	_, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST,
		uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), noFollow|cmnExtended, 0)
	if errno != 0 || binary.LittleEndian.Uint32(buf[0:]) < 12 {
		return 0, false
	}
	return int64(binary.LittleEndian.Uint64(buf[4:])), true
}
