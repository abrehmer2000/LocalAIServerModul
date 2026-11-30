package agent

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// detectRAM returns total physical memory via GlobalMemoryStatusEx.
func detectRAM() uint64 {
	var st struct {
		Length               uint32
		MemoryLoad           uint32
		TotalPhys            uint64
		AvailPhys            uint64
		TotalPage            uint64
		AvailPage            uint64
		TotalVirt            uint64
		AvailVirt            uint64
		AvailExtendedVirtual uint64
	}
	st.Length = uint32(unsafe.Sizeof(st))
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(&st))); r == 0 {
		return 0
	}
	return st.TotalPhys
}
