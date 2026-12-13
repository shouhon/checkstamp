// Package workspace は、作業ディレクトリ内の通常ファイルとディレクトリを扱う。
package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const fileNameNormalizedVolumeNone = 0x4

var (
	ErrPath                  = errors.New("作業ディレクトリ内の相対パスを指定してください。")
	ErrUnsupported           = errors.New("リンク、再解析ポイント、特殊ファイルは扱えません。")
	ErrRead                  = errors.New("対象の種類または内容を読み取れませんでした。")
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	getFinalPathNameByHandle = kernel32.NewProc("GetFinalPathNameByHandleW")
)

// Normalize はWindowsの曖昧な別名や代替データストリームを拒否し、区切りを / にそろえる。
func Normalize(name string) (string, error) {
	if !filepath.IsLocal(name) || strings.ContainsAny(name, ":\x00*?\"<>|") {
		return "", ErrPath
	}
	for _, part := range strings.Split(strings.ReplaceAll(name, `\`, "/"), "/") {
		if part != "." && part != ".." && (strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ")) {
			return "", ErrPath
		}
	}
	return filepath.ToSlash(filepath.Clean(name)), nil
}

// Excluded は入力から除外する管理領域の先頭パスを返す。
func Excluded(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, ".checkstamp") {
			return strings.Join(parts[:i+1], "/")
		}
	}
	return ""
}

// Check はリンクとすべてのWindows再解析ポイント、特殊ファイルを拒否する。
func Check(info os.FileInfo) error {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return ErrRead
	}
	if attrs.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
		return ErrUnsupported
	}
	return nil
}

// OpenFile は単一の名前を参照先へ移動せず開き、通常ファイルまたはディレクトリであることを確認する。
func OpenFile(root *os.Root, name string, flags int, perm os.FileMode) (*os.File, error) {
	f, err := root.OpenFile(name, flags|syscall.FILE_FLAG_OPEN_REPARSE_POINT, perm)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		err = Check(info)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// ActualName は開いたハンドルから、ディスク上の最終構成要素の実名を返す。
// 指定名と大文字小文字を除いて一致しない場合は失敗とする。
func ActualName(f *os.File, expected string) (string, error) {
	if expected == "." {
		return ".", nil
	}
	handle := f.Fd()
	size := 260
	var pathText string
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]uint16, size)
		n, _, _ := getFinalPathNameByHandle.Call(handle, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), fileNameNormalizedVolumeNone)
		runtime.KeepAlive(f)
		if n == 0 || n > 65536 {
			return "", ErrRead
		}
		if int(n) < len(buf) {
			pathText = syscall.UTF16ToString(buf[:n])
			break
		}
		if int(n) <= len(buf) {
			return "", ErrRead
		}
		size = int(n)
	}
	if pathText == "" {
		return "", ErrRead
	}
	pathText = strings.TrimRight(pathText, `\`)
	idx := strings.LastIndexByte(pathText, '\\')
	if idx < 0 || idx+1 >= len(pathText) {
		return "", ErrRead
	}
	actual := pathText[idx+1:]
	if actual == "." || actual == ".." || strings.ToLower(actual) != strings.ToLower(expected) {
		return "", ErrRead
	}
	return actual, nil
}

// OpenDir は単一のディレクトリ名を検査して開く。途中で対象が入れ替わった場合も拒否する。
func OpenDir(parent *os.Root, name string) (*os.Root, error) {
	root, _, err := openDir(parent, name, false)
	return root, err
}

// OpenDirWithName は単一のディレクトリ名を検査して開き、ディスク上の実名も返す。
func OpenDirWithName(parent *os.Root, name string) (*os.Root, string, error) {
	return openDir(parent, name, true)
}

func openDir(parent *os.Root, name string, resolveName bool) (*os.Root, string, error) {
	f, err := OpenFile(parent, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.IsDir() {
		return nil, "", ErrRead
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, "", err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		root.Close()
		return nil, "", ErrRead
	}
	actual := name
	if resolveName && name != "." {
		actual, err = ActualName(f, name)
		if err != nil {
			root.Close()
			return nil, "", err
		}
	}
	return root, actual, nil
}
