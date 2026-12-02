package main

import (
	"encoding/binary"
	"unsafe"

	"golang.org/x/sys/unix"
)

func cloneFile(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}

const (
	attrBitMapCount      = 5
	attrCmnextPrivSize   = 0x00000008
	fsoptNoFollow        = 0x00000001
	fsoptAttrCmnExtended = 0x00000020
)

type attrList struct {
	bitmapCount uint16
	reserved    uint16
	commonAttr  uint32
	volAttr     uint32
	dirAttr     uint32
	fileAttr    uint32
	forkAttr    uint32
}

// privateSize reports the bytes of path not shared with any clone (APFS ATTR_CMNEXT_PRIVATESIZE).
func privateSize(path string) (int64, bool) {
	p, err := unix.BytePtrFromString(path)
	if err != nil {
		return 0, false
	}
	al := attrList{bitmapCount: attrBitMapCount, forkAttr: attrCmnextPrivSize}
	var buf [16]byte
	_, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST,
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&al)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		fsoptNoFollow|fsoptAttrCmnExtended, 0)
	if errno != 0 || binary.LittleEndian.Uint32(buf[0:4]) < 12 {
		return 0, false
	}
	return int64(binary.LittleEndian.Uint64(buf[4:12])), true
}
