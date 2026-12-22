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

// Where path's data sits on the volume, from fcntl(F_LOG2PHYS_EXT): files with the same key share it, unlike
// files that are each cloned to some other copy. The key is "" when unknown; APFS data can always be shared.
func dataKey(path string) (key string, shareable bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", true
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", true
	}
	// struct log2phys is packed: u32 flags, then off_t contigbytes and devoffset, each in for the query
	// (bytes wanted, file offset) and out for the answer (contiguous bytes, device offset).
	var buf [20]byte
	ne := binary.NativeEndian
	var b strings.Builder
	for off := int64(0); off < info.Size(); {
		ne.PutUint32(buf[0:], 0)
		ne.PutUint64(buf[4:], uint64(info.Size()-off))
		ne.PutUint64(buf[12:], uint64(off))
		_, _, errno := unix.Syscall(unix.SYS_FCNTL, f.Fd(), unix.F_LOG2PHYS_EXT, uintptr(unsafe.Pointer(&buf[0])))
		n := int64(ne.Uint64(buf[4:]))
		if errno != 0 || n <= 0 {
			return "", true
		}
		fmt.Fprintf(&b, "%d+%d,", ne.Uint64(buf[12:]), n)
		off += n
	}
	return b.String(), true
}
