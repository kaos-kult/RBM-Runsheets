//go:build windows

// Package winaudio reads the default sound output's name, volume and mute
// state through the Windows Core Audio API (design 15.2a). Standard library
// only: COM is called directly through each interface's function table.
//
// NOT YET RUN ON WINDOWS: it compiles for Windows, but must be checked on a
// studio PC with `rbm audio-check` before it is relied on.
package winaudio

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidMMDeviceEnumerator = guid{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = guid{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioEndpointVolume = guid{0x5CDF2C82, 0x841E, 0x4546, [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A}}
	// PKEY_Device_FriendlyName
	pkeyFriendlyName = propertyKey{guid{0xA45C254E, 0xDF1C, 0x4EFD, [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0}}, 14}

	ole32                = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procPropVariantClear = ole32.NewProc("PropVariantClear")
)

type propertyKey struct {
	Fmtid guid
	Pid   uint32
}

// propVariant is PROPVARIANT: a 2-byte type tag, padding, then the value.
type propVariant struct {
	Vt  uint16
	_   [6]byte
	Val uintptr
	_   uintptr
}

const (
	clsctxAll       = 0x17
	eRender         = 0
	eConsole        = 0
	stgmRead        = 0
	vtLPWSTR        = 31
	coinitMultithrd = 0x0
	sFalse          = 1
	rpcEChangedMode = 0x80010106
)

// Status is the default output as Windows sees it.
type Status struct {
	Name   string
	Volume float32 // 0..1
	Muted  bool
}

// ptr turns an address returned by Windows into a pointer. The memory belongs
// to Windows (not the Go heap), so the garbage collector never moves it.
func ptr(addr uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&addr)) }

// call invokes method i of a COM object's function table.
func call(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(ptr(obj))
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(i)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func release(obj uintptr) {
	if obj != 0 {
		call(obj, 2)
	}
}

func hr(r uintptr, what string) error {
	if int32(r) < 0 {
		return fmt.Errorf("%s failed: 0x%08X", what, uint32(r))
	}
	return nil
}

// Read returns the default output's name, volume and mute state.
func Read() (Status, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var st Status
	r, _, _ := procCoInitializeEx.Call(0, coinitMultithrd)
	if r != rpcEChangedMode {
		if err := hr(r, "CoInitializeEx"); err != nil {
			return st, err
		}
		if r == 0 || r == sFalse {
			defer procCoUninitialize.Call()
		}
	}
	var enum uintptr
	r, _, _ = procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum)))
	if err := hr(r, "CoCreateInstance(MMDeviceEnumerator)"); err != nil {
		return st, err
	}
	defer release(enum)

	var dev uintptr // IMMDeviceEnumerator::GetDefaultAudioEndpoint
	if err := hr(call(enum, 4, eRender, eConsole, uintptr(unsafe.Pointer(&dev))), "GetDefaultAudioEndpoint"); err != nil {
		return st, err
	}
	if dev == 0 {
		return st, errors.New("no default sound output")
	}
	defer release(dev)

	var props uintptr // IMMDevice::OpenPropertyStore
	if err := hr(call(dev, 4, stgmRead, uintptr(unsafe.Pointer(&props))), "OpenPropertyStore"); err == nil && props != 0 {
		var pv propVariant // IPropertyStore::GetValue
		if hr(call(props, 5, uintptr(unsafe.Pointer(&pkeyFriendlyName)), uintptr(unsafe.Pointer(&pv))), "GetValue") == nil &&
			pv.Vt == vtLPWSTR && pv.Val != 0 {
			st.Name = utf16PtrToString(pv.Val)
		}
		procPropVariantClear.Call(uintptr(unsafe.Pointer(&pv)))
		release(props)
	}

	var vol uintptr // IMMDevice::Activate(IAudioEndpointVolume)
	if err := hr(call(dev, 3, uintptr(unsafe.Pointer(&iidIAudioEndpointVolume)), clsctxAll, 0, uintptr(unsafe.Pointer(&vol))), "Activate(IAudioEndpointVolume)"); err != nil {
		return st, err
	}
	defer release(vol)
	var level float32 // IAudioEndpointVolume::GetMasterVolumeLevelScalar
	if err := hr(call(vol, 9, uintptr(unsafe.Pointer(&level))), "GetMasterVolumeLevelScalar"); err != nil {
		return st, err
	}
	var muted int32 // IAudioEndpointVolume::GetMute
	if err := hr(call(vol, 15, uintptr(unsafe.Pointer(&muted))), "GetMute"); err != nil {
		return st, err
	}
	st.Volume, st.Muted = level, muted != 0
	return st, nil
}

func utf16PtrToString(addr uintptr) string {
	p := ptr(addr)
	n := 0
	for n < 512 && *(*uint16)(unsafe.Add(p, n*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(p), n))
}

// Supported reports whether this platform can be checked.
const Supported = true
