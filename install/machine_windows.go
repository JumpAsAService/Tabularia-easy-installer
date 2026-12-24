package install

import (
	_ "time/tzdata" // Windows has none that Go can read
	"unsafe"

	"golang.org/x/sys/windows"
)

func diskFree(dir string) (int64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return 0, err
	}
	return int64(free), nil
}

// systemZone asks the ICU that Windows has had since 2019: Windows itself has names of its
// own for the time zones.
func systemZone() string {
	ask := windows.NewLazySystemDLL("icu.dll").NewProc("ucal_getDefaultTimeZone")
	if ask.Find() != nil {
		return ""
	}
	var name [64]uint16
	var status int32
	ask.Call(uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), uintptr(unsafe.Pointer(&status)))
	if status > 0 {
		return ""
	}
	return windows.UTF16ToString(name[:])
}
