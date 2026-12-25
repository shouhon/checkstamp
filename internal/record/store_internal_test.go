package record

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shouhon/checkstamp/internal/input"
	"github.com/shouhon/checkstamp/internal/version"
)

func TestWriteCreateOnlyDoesNotOverwriteOrLeaveEmptyFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "入力"), []byte("本文"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := input.Collect(dir, []string{"入力"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	run, err := store.Start("既存", filepath.Join(dir, "検証.exe"), nil, before)
	if err != nil {
		t.Fatal(err)
	}
	runsDir := filepath.Join(dir, ".checkstamp", "runs")
	targetPath := filepath.Join(runsDir, run.ID()+".json")
	original, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}

	duplicate := Record{
		SchemaVersion: SchemaVersion,
		Tool:          Tool{Name: "checkstamp", Version: version.String()},
		Command:       "run",
		RunID:         run.ID(),
		Label:         "衝突",
		Phase:         "started",
		StartedAt:     time.Now().UTC(),
		Conditions:    Conditions{WorkingDirectory: dir, Executable: filepath.Join(dir, "検証.exe"), ArgumentsSHA256: HashArguments(nil)},
		Coverage:      CoverageLimits(),
		Before:        before,
		Changes:       []input.Change{},
	}
	duplicate.Status, duplicate.Issues = outcome(duplicate)

	err = store.write(duplicate, true)
	if !errors.Is(err, ErrWriteFile) {
		t.Fatalf("既存記録との衝突を拒否していません: %v", err)
	}
	after, err := os.ReadFile(targetPath)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("衝突失敗時に既存の記録が変更されました")
	}
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != run.ID()+".json" {
		t.Fatalf("衝突失敗後に一時ファイルや空ファイルが残っています: %d件", len(entries))
	}
}

func TestRenameExclusiveDirect(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old.tmp"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	parent, err := openWorkingDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	if err := renameExclusive(parent, "old.tmp", "new.json"); err != nil {
		t.Fatalf("renameExclusive failed: %T %v", err, err)
	}
	// 同名ファイルが既に存在する場合は上書きせずos.ErrExistで失敗すること。
	if err := os.WriteFile(filepath.Join(dir, "old2.tmp"), []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := renameExclusive(parent, "old2.tmp", "new.json"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("既存ファイルへの衝突がos.ErrExistになりません: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "new.json"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("衝突時に既存ファイルの内容が変わりました: %q %v", string(got), err)
	}
}
