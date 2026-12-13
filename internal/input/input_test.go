package input_test

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"unicode/utf16"

	"github.com/shouhon/checkstamp/internal/input"
)

func write(t *testing.T, directory, name, content string) {
	t.Helper()
	file := filepath.Join(directory, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCollectIncludesHiddenFilesAndEmptyDirectories(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "日本語 空白/a.txt", "検証用の本文")
	write(t, dir, ".隠しファイル", "隠しファイル")
	hidden, err := syscall.UTF16PtrFromString(filepath.Join(dir, ".隠しファイル"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(hidden, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "空"), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, ".GIT/秘密", "除外")
	write(t, dir, "日本語 空白/.checkstamp/秘密", "除外")
	snapshot, err := input.Collect(dir, []string{".", "日本語 空白/./a.txt", "."})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, entry := range snapshot.Entries {
		paths = append(paths, entry.Path)
	}
	want := []string{".", ".隠しファイル", "日本語 空白", "日本語 空白/a.txt", "空"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("入力一覧 = %v、期待値 = %v", paths, want)
	}
	if !reflect.DeepEqual(snapshot.Excluded, []string{".GIT", "日本語 空白/.checkstamp"}) {
		t.Fatalf("除外範囲 = %v", snapshot.Excluded)
	}
	sum := sha256.Sum256([]byte("検証用の本文"))
	if snapshot.Entries[3].SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("内容のSHA-256が一致しません")
	}
	if snapshot.Entries[4].Kind != "directory" || snapshot.Entries[4].SHA256 != "" {
		t.Fatal("空ディレクトリの種類が保持されていません")
	}
}

func TestRejectInputsBeforeCollection(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name   string
		inputs []string
		want   error
	}{
		{"指定なし", nil, input.ErrArguments},
		{"空文字", []string{""}, input.ErrArguments},
		{"範囲外", []string{"../秘密"}, input.ErrArguments},
		{"絶対パス", []string{dir}, input.ErrArguments},
		{"ドライブ相対", []string{"C:秘密"}, input.ErrArguments},
		{"代替データストリーム", []string{"入力:秘密"}, input.ErrArguments},
		{"予約名", []string{"NUL"}, input.ErrArguments},
		{"曖昧な末尾", []string{"src. /file"}, input.ErrArguments},
		{"除外領域", []string{"src/.GiT/config"}, input.ErrExcluded},
		{"存在しない入力", []string{"存在しない検証用の非公開入力"}, input.ErrMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := input.Collect(dir, tc.inputs)
			if !errors.Is(err, tc.want) {
				t.Fatalf("失敗の種類 = %v、期待値 = %v", err, tc.want)
			}
			if got.Entries != nil {
				t.Fatal("失敗時に部分的な入力一覧が返されています")
			}
			if strings.Contains(err.Error(), "非公開入力") {
				t.Fatal("入力の生値が診断へ混入しています")
			}
		})
	}
}

func TestDifferencesIncludeDeletionAndTypeReplacement(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "src/変更", "前")
	write(t, dir, "src/削除", "削除")
	write(t, dir, "src/入替", "通常ファイル")
	if err := os.Mkdir(filepath.Join(dir, "src/空の削除"), 0700); err != nil {
		t.Fatal(err)
	}
	before, err := input.Collect(dir, []string{"src"})
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "src/変更", "後")
	if err := os.Remove(filepath.Join(dir, "src/削除")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "src/入替")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "src/空の削除")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "src/入替"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "src/空の追加"), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "src/追加", "追加")
	after, err := input.Recollect(dir, before.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	got := input.Diff(before, after)
	var summary []string
	for _, change := range got {
		summary = append(summary, change.Path+":"+change.Kind)
	}
	want := []string{"src/入替:modified", "src/削除:removed", "src/変更:modified", "src/空の削除:removed", "src/空の追加:added", "src/追加:added"}
	if !reflect.DeepEqual(summary, want) {
		t.Fatalf("差分 = %v、期待値 = %v", summary, want)
	}
	if got[0].Before.Kind != "file" || got[0].After.Kind != "directory" {
		t.Fatal("種類の入替が保持されていません")
	}
}

func TestMissingRootAndReplacedAncestorAreChanges(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "parent/file", "内容")
	before, err := input.Collect(dir, []string{"parent/file"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "parent/file")); err != nil {
		t.Fatal(err)
	}
	after, err := input.Recollect(dir, before.Inputs)
	if err != nil || len(input.Diff(before, after)) != 1 {
		t.Fatal("明示した入力の削除を検出できません")
	}
	if err := os.Remove(filepath.Join(dir, "parent")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "parent", "祖先を通常ファイルに入替")
	if _, err := input.Recollect(dir, before.Inputs); err != nil {
		t.Fatal("祖先の種類変更を読取失敗として扱っています")
	}
}

func TestInputReadFailureIsNotDeletion(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "秘密の入力", "内容")
	before, err := input.Collect(dir, []string{"秘密の入力"})
	if err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(filepath.Join(dir, "秘密の入力"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(lock)
	if _, err := input.Recollect(dir, before.Inputs); !errors.Is(err, input.ErrRead) {
		t.Fatalf("読取失敗 = %v", err)
	}
}

func TestSymbolicLinksAreNotFollowed(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "秘密", "外部の内容")
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skipf("シンボリックリンクを作成できません: %v", err)
	}
	for _, name := range []string{".", "link", "link/秘密"} {
		if _, err := input.Collect(dir, []string{name}); !errors.Is(err, input.ErrUnsupported) {
			t.Fatalf("リンク入力を拒否していません: %v", err)
		}
	}
}

func TestJunctionIsNotFollowed(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "秘密", "外部の内容")
	link := filepath.Join(dir, "junction")
	if err := os.Mkdir(link, 0700); err != nil {
		t.Fatal(err)
	}
	linkName, err := syscall.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := syscall.CreateFile(linkName, syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	// REPARSE_DATA_BUFFERのマウントポイント形式。検証用ディレクトリにだけ設定する。
	substitute := utf16.Encode([]rune(`\??\` + outside))
	printName := utf16.Encode([]rune(outside))
	buffer := make([]byte, 16+2*(len(substitute)+1+len(printName)+1))
	binary.LittleEndian.PutUint32(buffer[0:], 0xa0000003)
	binary.LittleEndian.PutUint16(buffer[4:], uint16(len(buffer)-8))
	binary.LittleEndian.PutUint16(buffer[10:], uint16(2*len(substitute)))
	binary.LittleEndian.PutUint16(buffer[12:], uint16(2*(len(substitute)+1)))
	binary.LittleEndian.PutUint16(buffer[14:], uint16(2*len(printName)))
	for i, c := range substitute {
		binary.LittleEndian.PutUint16(buffer[16+2*i:], c)
	}
	for i, c := range printName {
		binary.LittleEndian.PutUint16(buffer[16+2*(len(substitute)+1+i):], c)
	}
	var returned uint32
	err = syscall.DeviceIoControl(handle, 0x000900a4, &buffer[0], uint32(len(buffer)), nil, 0, &returned, nil)
	syscall.CloseHandle(handle)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(link) })
	for _, name := range []string{".", "junction", "junction/秘密"} {
		if _, err := input.Collect(dir, []string{name}); !errors.Is(err, input.ErrUnsupported) {
			t.Fatalf("ジャンクションを拒否していません: %v", err)
		}
	}
}

func TestCaseOnlyRenameIsDetected(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "before.txt", "同じ内容")
	before, err := input.Collect(dir, []string{"."})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "before.txt"), filepath.Join(dir, "BEFORE.txt")); err != nil {
		t.Fatal(err)
	}
	after, err := input.Recollect(dir, before.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	if changes := input.Diff(before, after); len(changes) != 1 || changes[0].Kind != "modified" {
		t.Fatalf("名前の変更を検出できません: %v", changes)
	}
}

func TestCaseOnlyRenameDirectFileAndDirectories(t *testing.T) {
	t.Run("直接指定したファイルの改名", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "src/Widget.ts", "export const id = 1")
		write(t, dir, "src/other.ts", "export const other = 1")
		before, err := input.Collect(dir, []string{"src/Widget.ts"})
		if err != nil {
			t.Fatal(err)
		}
		if len(before.Entries) != 1 || before.Entries[0].Path != "src/Widget.ts" {
			t.Fatalf("収集した実名が一致しません: %+v", before.Entries)
		}
		// 同じディレクトリの別ファイルを変更しても、直接指定した入力の範囲は変えない。
		write(t, dir, "src/other.ts", "export const other = 2")
		write(t, dir, "src/added.ts", "export const added = 3")
		unchanged, err := input.Recollect(dir, before.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		if changes := input.Diff(before, unchanged); len(changes) != 0 {
			t.Fatalf("別ファイルの変更が直接指定の差分に含まれました: %+v", changes)
		}
		if err := os.Rename(filepath.Join(dir, "src/Widget.ts"), filepath.Join(dir, "src/widget.ts")); err != nil {
			t.Fatal(err)
		}
		after, err := input.Recollect(dir, before.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		changes := input.Diff(before, after)
		if len(changes) != 1 || changes[0].Kind != "modified" || changes[0].Path != "src/widget.ts" || changes[0].Before.Path != "src/Widget.ts" || changes[0].After.Path != "src/widget.ts" {
			t.Fatalf("直接指定したファイルの改名差分が一致しません: %+v", changes)
		}
	})

	t.Run("初回から指定表記だけが実名と違う場合", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "src/Widget.ts", "export const id = 1")
		before, err := input.Collect(dir, []string{"src/widget.ts"})
		if err != nil {
			t.Fatal(err)
		}
		if len(before.Entries) != 1 || before.Entries[0].Path != "src/Widget.ts" {
			t.Fatalf("初回収集で実名を取得できていません: %+v", before.Entries)
		}
		same, err := input.Recollect(dir, before.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		if changes := input.Diff(before, same); len(changes) != 0 {
			t.Fatalf("改名がないのに差分が出ています: %+v", changes)
		}
		if err := os.Rename(filepath.Join(dir, "src/Widget.ts"), filepath.Join(dir, "src/widget.ts")); err != nil {
			t.Fatal(err)
		}
		after, err := input.Recollect(dir, before.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		changes := input.Diff(before, after)
		if len(changes) != 1 || changes[0].Kind != "modified" || changes[0].Before.Path != "src/Widget.ts" || changes[0].After.Path != "src/widget.ts" {
			t.Fatalf("実名からの改名を検出できません: %+v", changes)
		}
	})

	t.Run("親ディレクトリや中間ディレクトリの改名", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "src/Widget.ts", "export const id = 1")
		beforeFile, err := input.Collect(dir, []string{"src/Widget.ts"})
		if err != nil {
			t.Fatal(err)
		}
		beforeDir, err := input.Collect(dir, []string{"src"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, "src"), filepath.Join(dir, "Src")); err != nil {
			t.Fatal(err)
		}
		afterFile, err := input.Recollect(dir, beforeFile.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		fileChanges := input.Diff(beforeFile, afterFile)
		if len(fileChanges) != 1 || fileChanges[0].Before.Path != "src/Widget.ts" || fileChanges[0].After.Path != "Src/Widget.ts" {
			t.Fatalf("中間ディレクトリの改名を検出できません: %+v", fileChanges)
		}
		afterDir, err := input.Recollect(dir, beforeDir.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		dirChanges := input.Diff(beforeDir, afterDir)
		if len(dirChanges) != 2 || dirChanges[0].Before.Path != "src" || dirChanges[0].After.Path != "Src" || dirChanges[1].Before.Path != "src/Widget.ts" || dirChanges[1].After.Path != "Src/Widget.ts" {
			t.Fatalf("直接指定したディレクトリの改名を検出できません: %+v", dirChanges)
		}
	})

	t.Run("重なる入力の実名統一", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "Src/Widget.ts", "export const id = 1")
		write(t, dir, "日本語 空白/Widget.ts", "export const id = 2")
		snapshot, err := input.Collect(dir, []string{"SRC/widget.ts", "src", "日本語 空白/widget.ts", "日本語 空白"})
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, entry := range snapshot.Entries {
			paths = append(paths, entry.Path)
		}
		want := []string{"Src", "Src/Widget.ts", "日本語 空白", "日本語 空白/Widget.ts"}
		if !reflect.DeepEqual(paths, want) {
			t.Fatalf("重なる入力の実名一覧 = %v、期待値 = %v", paths, want)
		}
	})

	t.Run("ハードリンクの実名", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "Src/Alpha.txt", "同じ実体")
		if err := os.Link(filepath.Join(dir, "Src/Alpha.txt"), filepath.Join(dir, "Src/Beta.txt")); err != nil {
			t.Skipf("ハードリンクを作成できません: %v", err)
		}
		snapshot, err := input.Collect(dir, []string{"SRC/beta.txt"})
		if err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Entries) != 1 || snapshot.Entries[0].Path != "Src/Beta.txt" {
			t.Fatalf("ハードリンクの実名が一致しません: %+v", snapshot.Entries)
		}
	})
}
