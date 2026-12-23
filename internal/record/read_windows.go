package record

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/shouhon/checkstamp/internal/workspace"
)

var (
	ntdll                 = syscall.NewLazyDLL("ntdll.dll")
	ntCreateFile          = ntdll.NewProc("NtCreateFile")
	rtlNtStatusToDosError = ntdll.NewProc("RtlNtStatusToDosError")
)

// FILE_READ_DATA と FILE_LIST_DIRECTORY は同じビット。拡張属性やACLの読取権限は要求しない。
const (
	readAccess = 0x0001 | 0x0080 | syscall.SYNCHRONIZE // 本文または列挙、基本属性、同期
	shareAll   = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
)

type readHandle struct {
	*os.File
	info os.FileInfo
}

func openWorkingDirectory(path string) (*readHandle, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, readAccess, shareAll, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	return checkedHandle(h, true)
}

// openChild は検査済みの親ハンドル直下の1要素だけを開く。名前から絶対パスを組み直さない。
func openChild(parent *readHandle, name string, directory bool) (*readHandle, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
		return nil, workspace.ErrPath
	}
	buf, err := syscall.UTF16FromString(name)
	if err != nil || len(buf) > 0xffff/2 {
		return nil, workspace.ErrPath
	}
	type unicodeString struct {
		length, capacity uint16
		buffer           *uint16
	}
	type objectAttributes struct {
		length        uint32
		root          syscall.Handle
		name          *unicodeString
		attributes    uint32
		security, qos uintptr
	}
	const (
		caseInsensitive = 0x40
		fileOpen        = 1
		synchronousIO   = 0x20
		openReparse     = 0x00200000
	)
	us := unicodeString{uint16((len(buf) - 1) * 2), uint16(len(buf) * 2), &buf[0]}
	attrs := objectAttributes{root: syscall.Handle(parent.Fd()), name: &us, attributes: caseInsensitive}
	attrs.length = uint32(unsafe.Sizeof(attrs))
	var handle syscall.Handle
	var ioStatus [2]uintptr
	status, _, _ := ntCreateFile.Call(
		uintptr(unsafe.Pointer(&handle)), readAccess, uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&ioStatus)), 0, 0, shareAll, fileOpen, synchronousIO|openReparse, 0, 0,
	)
	runtime.KeepAlive(parent)
	if int32(status) < 0 {
		// 直下の名前が存在しない場合だけ、未作成の保存先として扱える。
		if uint32(status) == 0xc0000034 { // STATUS_OBJECT_NAME_NOT_FOUND
			return nil, syscall.ERROR_FILE_NOT_FOUND
		}
		code, _, _ := rtlNtStatusToDosError.Call(status)
		if code == 0 || code == 317 || code == uintptr(syscall.ERROR_FILE_NOT_FOUND) {
			return nil, ErrRead
		}
		return nil, syscall.Errno(code)
	}
	return checkedHandle(handle, directory)
}

func checkedHandle(handle syscall.Handle, directory bool) (*readHandle, error) {
	f := os.NewFile(uintptr(handle), "")
	info, err := f.Stat()
	if err == nil {
		err = workspace.Check(info)
	}
	if err == nil && info.IsDir() != directory {
		err = workspace.ErrUnsupported
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return &readHandle{f, info}, nil
}
