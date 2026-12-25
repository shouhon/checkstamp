package record_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shouhon/checkstamp/internal/input"
	"github.com/shouhon/checkstamp/internal/record"
)

func setup(t *testing.T) (string, *record.Store, input.Snapshot) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "入力"), []byte("検証用の非公開本文"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := input.Collect(dir, []string{"入力"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := record.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return dir, store, before
}

func start(t *testing.T, dir string, store *record.Store, before input.Snapshot) *record.Run {
	t.Helper()
	run, err := store.Start("同名のラベル", filepath.Join(dir, "検証.exe"), []string{"検証用の非公開引数", "", "引用\"と空白 日本語\\"}, before)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestStartedAndCompletedRecords(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	started, err := store.Load(run.ID())
	if !errors.Is(err, record.ErrIncomplete) || started.Status != "unknown" || started.ChildExitCode != nil {
		t.Fatalf("開始済みの記録 = %+v、失敗 = %v", started, err)
	}
	finished, err := run.Complete(0, &before, false)
	if err != nil || finished.Status != "valid" {
		t.Fatalf("完了結果 = %+v、失敗 = %v", finished, err)
	}
	loaded, err := store.Load(run.ID())
	if err != nil || !reflect.DeepEqual(loaded, finished) {
		t.Fatalf("保存内容と完了結果が一致しません: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".checkstamp/runs", run.ID()+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"検証用の非公開引数", "検証用の非公開本文", "引用\"と空白"} {
		if bytes.Contains(data, []byte(private)) {
			t.Fatal("本文または引数の生値が記録に保存されています")
		}
	}
	if len(loaded.Coverage.Omitted) == 0 || len(loaded.Coverage.Unverified) == 0 {
		t.Fatal("有効範囲の制限が記録されていません")
	}
	if _, err := run.Complete(1, &before, false); !errors.Is(err, record.ErrWrite) {
		t.Fatal("完了記録を再度上書きできてしまいます")
	}
}

func TestOutcomePriorityRetainsCoexistingFacts(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		exit                          int
		interrupted, missing, changed bool
		status                        string
		issues                        []string
	}{
		{"成功", 0, false, false, false, "valid", nil},
		{"入力変更", 0, false, false, true, "unstable", []string{"input_changed"}},
		{"失敗と変更", 64, false, false, true, "failed", []string{"child_failed", "input_changed"}},
		{"中断と失敗と変更", 125, true, false, true, "interrupted", []string{"interrupted", "child_failed", "input_changed"}},
		{"読取失敗と中断", 2, true, true, false, "unknown", []string{"input_read_failed", "interrupted", "child_failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, store, before := setup(t)
			run := start(t, dir, store, before)
			after := before
			if tc.changed {
				if err := os.WriteFile(filepath.Join(dir, "入力"), []byte("変更後"), 0600); err != nil {
					t.Fatal(err)
				}
				var err error
				after, err = input.Recollect(dir, before.Inputs)
				if err != nil {
					t.Fatal(err)
				}
			}
			current := &after
			if tc.missing {
				current = nil
			}
			result, err := run.Complete(tc.exit, current, tc.interrupted)
			if err != nil || result.Status != tc.status || *result.ChildExitCode != tc.exit {
				t.Fatalf("結果 = %+v、失敗 = %v", result, err)
			}
			var codes []string
			for _, issue := range result.Issues {
				codes = append(codes, issue.Code)
			}
			if !reflect.DeepEqual(codes, tc.issues) {
				t.Fatalf("併存する事実 = %v、期待値 = %v", codes, tc.issues)
			}
			if _, err := store.Load(run.ID()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOwnershipAndReadOnlyOpening(t *testing.T) {
	for _, kind := range []string{"未所有の空ディレクトリ", "別用途のファイル", "不正な所有情報"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			storage := filepath.Join(dir, ".checkstamp")
			if kind == "別用途のファイル" {
				if err := os.WriteFile(storage, []byte("別用途"), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(storage, 0700); err != nil {
					t.Fatal(err)
				}
				if kind == "不正な所有情報" {
					if err := os.WriteFile(filepath.Join(storage, "owner"), []byte("別用途"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if store, err := record.Open(dir); !errors.Is(err, record.ErrOwnership) {
				if store != nil {
					store.Close()
				}
				t.Fatalf("別用途の領域を拒否していません: %v", err)
			}
			if _, err := os.Stat(filepath.Join(storage, "runs")); err == nil {
				t.Fatal("未所有の領域へ書き込んでいます")
			}
		})
	}
	dir := t.TempDir()
	if store, err := record.OpenReadOnly(dir); err == nil {
		store.Close()
		t.Fatal("存在しない保存先を開いています")
	}
	children, err := os.ReadDir(dir)
	if err != nil || len(children) != 0 {
		t.Fatal("読取用の処理が保存先を作成しています")
	}
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	reader, err := record.OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.Load(run.ID()); !errors.Is(err, record.ErrIncomplete) {
		t.Fatal(err)
	}
	if _, err := reader.Start("書込禁止", filepath.Join(dir, "検証.exe"), nil, before); !errors.Is(err, record.ErrWrite) {
		t.Fatal("読取専用の保存先から書き込めます")
	}
}

func TestCorruptAndUnknownRecordsAreRejected(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	if _, err := run.Complete(0, &before, false); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, ".checkstamp/runs", run.ID()+".json")
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		transform func([]byte) []byte
		want      error
	}{
		{"切断", func(b []byte) []byte { return b[:len(b)/2] }, record.ErrCorrupt},
		{"空", func([]byte) []byte { return nil }, record.ErrCorrupt},
		{"必要情報なし", func([]byte) []byte { return []byte(`{"schema_version":1}`) }, record.ErrCorrupt},
		{"未知形式", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema_version":2`), []byte(`"schema_version":999`), 1)
		}, record.ErrSchema},
		{"余分な情報", func(b []byte) []byte { return append([]byte(`{"private":"検証用の非公開エラー",`), b[1:]...) }, record.ErrCorrupt},
		{"判定の矛盾", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"status":"valid"`), []byte(`"status":"failed"`), 1)
		}, record.ErrCorrupt},
		{"重複キー", func(b []byte) []byte { return append([]byte(`{"status":"failed",`), b[1:]...) }, record.ErrCorrupt},
		{"終了コード欠落", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"child_exit_code":0`), []byte(`"child_exit_code":null`), 1)
		}, record.ErrCorrupt},
		{"必須の真偽値欠落", func(b []byte) []byte { return bytes.Replace(b, []byte(`,"interrupted":false`), nil, 1) }, record.ErrCorrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(name, tc.transform(data), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Load(run.ID()); !errors.Is(err, tc.want) {
				t.Fatalf("失敗 = %v、期待値 = %v", err, tc.want)
			} else if strings.Contains(err.Error(), "非公開エラー") {
				t.Fatal("エラーの本文が診断に混入しています")
			}
		})
	}
	if _, err := store.Load("../検証用の非公開ID"); !errors.Is(err, record.ErrID) {
		t.Fatal("範囲外の実行IDを拒否していません")
	}
}

func TestStorageDiagnostics(t *testing.T) {
	t.Parallel()
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	if _, err := run.Complete(1, &before, false); err != nil {
		t.Fatal(err)
	}
	reader, err := record.OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	storage := filepath.Join(dir, ".checkstamp")
	name := filepath.Join(storage, "runs", run.ID()+".json")
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(data, []byte(`"code":"child_failed"`), []byte(`"code":"child_failed","operation":""`), 1)
	if err := os.WriteFile(name, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Load(run.ID()); !errors.Is(err, record.ErrCorrupt) {
		t.Fatal("出力専用の診断欄を保存形式として受理しました")
	}
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	// runs 自体を新しい親に戻しても、保存先を交換した事実を見落とさない。
	savedRuns := filepath.Join(dir, "saved-runs")
	if err := os.Rename(filepath.Join(storage, "runs"), savedRuns); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(storage, storage+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(storage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(storage+"-old", "owner"), filepath.Join(storage, "owner")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(savedRuns, filepath.Join(storage, "runs")); err != nil {
		t.Fatal(err)
	}
	_, err = reader.Load(run.ID())
	issue := record.ReadIssue(err)
	if !errors.Is(err, record.ErrRead) || issue.Operation != "verify_identity" || issue.Cause != "identity_mismatch" || issue.OSError != 0 {
		t.Fatalf("保存先の交換を検出できません: %+v", issue)
	}
	if _, err := store.Start("保存先の交換", filepath.Join(dir, "検証.exe"), nil, before); !errors.Is(err, record.ErrWriteLocation) {
		t.Fatalf("交換後の保存先へ書き込もうとしています: %v", err)
	}
	if err := os.WriteFile(filepath.Join(storage, "owner"), []byte("非公開の内容"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = record.OpenReadOnly(dir)
	issue = record.StorageIssue("storage_unavailable", "", err)
	if !errors.Is(err, record.ErrOwnership) || issue.Operation != "verify_owner" || issue.Cause != "owner_mismatch" || issue.OSError != 0 || strings.Contains(issue.Description, "非公開") {
		t.Fatalf("所有情報の不一致を安全に区別できません: %+v", issue)
	}
}

func TestLegacyRecordsAndExclusionValidation(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	if _, err := run.Complete(0, &before, false); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, ".checkstamp/runs", run.ID()+".json")
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	legacy := bytes.Replace(data, []byte(`"schema_version":2`), []byte(`"schema_version":1`), 1)
	legacy = bytes.ReplaceAll(legacy, []byte(`,"exclude_patterns":[]`), nil)
	if err := os.WriteFile(name, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if loaded, err := store.Load(run.ID()); err != nil || loaded.Status != "valid" || loaded.SchemaVersion != 1 {
		t.Fatalf("形式1の既存記録を読み取れません: %v", err)
	}
	for _, invalid := range [][]byte{
		bytes.ReplaceAll(data, []byte(`,"exclude_patterns":[]`), nil),
		bytes.ReplaceAll(data, []byte(`"exclude_patterns":[]`), []byte(`"exclude_patterns":null`)),
		bytes.ReplaceAll(data, []byte(`"exclude_patterns":[]`), []byte(`"exclude_patterns":["../外部"]`)),
		bytes.ReplaceAll(data, []byte(`"exclude_patterns":[]`), []byte(`"exclude_patterns":["入力"]`)),
		bytes.Replace(data, []byte(`"exclude_patterns":[]`), []byte(`"exclude_patterns":["*.tmp"]`), 1),
		bytes.Replace(data, []byte(`"schema_version":2`), []byte(`"schema_version":1`), 1),
		bytes.ReplaceAll(bytes.Replace(data, []byte(`"schema_version":2`), []byte(`"schema_version":1`), 1), []byte(`"exclude_patterns":[]`), []byte(`"exclude_patterns":null`)),
	} {
		if err := os.WriteFile(name, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(run.ID()); !errors.Is(err, record.ErrCorrupt) {
			t.Fatal("不足・不正・矛盾した除外条件を拒否していません")
		}
	}
}

func TestExclusionConditionsAreSavedIndependently(t *testing.T) {
	dir, store, _ := setup(t)
	before, err := input.Collect(dir, []string{"入力"}, "**/__pycache__/**")
	if err != nil {
		t.Fatal(err)
	}
	run := start(t, dir, store, before)
	before.ExcludePatterns[0] = "入力"
	after, err := input.Recollect(dir, before.Inputs, "**/__pycache__/**")
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := run.Complete(0, &after, false); err != nil || saved.Status != "valid" || saved.Before.ExcludePatterns[0] != "**/__pycache__/**" {
		t.Fatalf("呼出し元の変更で除外条件が変わりました: %v", err)
	}
}

func TestSaveFailureKeepsStartedRecord(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	store.Close()
	result, err := run.Complete(64, &before, false)
	if !errors.Is(err, record.ErrWrite) || result.Status != "unknown" || *result.ChildExitCode != 64 {
		t.Fatalf("保存失敗時の結果 = %+v、失敗 = %v", result, err)
	}
	reader, err := record.OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if saved, err := reader.Load(run.ID()); !errors.Is(err, record.ErrIncomplete) || saved.Status != "unknown" {
		t.Fatal("保存失敗した実行が完了扱いになっています")
	}
	if _, err := store.Start("起動前", filepath.Join(dir, "検証.exe"), nil, before); !errors.Is(err, record.ErrWriteLocation) || !errors.Is(err, record.ErrWrite) {
		t.Fatalf("開始前の保存失敗 = %v", err)
	}
}

func TestConcurrentRunsDoNotOverwriteAndReadersSeeWholeRecords(t *testing.T) {
	dir, store, before := setup(t)
	const count = 24
	ids := make(chan string, count)
	failures := make(chan error, count)
	var group sync.WaitGroup
	for range count {
		group.Go(func() {
			ownStore, err := record.Open(dir)
			if err != nil {
				failures <- err
				return
			}
			defer ownStore.Close()
			run, err := ownStore.Start("同名のラベル", filepath.Join(dir, "検証.exe"), nil, before)
			if err != nil {
				failures <- err
				return
			}
			ids <- run.ID()
			var reading sync.WaitGroup
			reading.Go(func() {
				for range 20 {
					if _, err := store.Load(run.ID()); err != nil && !errors.Is(err, record.ErrIncomplete) {
						failures <- err
						return
					}
				}
			})
			if _, err := run.Complete(0, &before, false); err != nil {
				failures <- err
			}
			reading.Wait()
		})
	}
	group.Wait()
	close(ids)
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	seen := make(map[string]bool)
	for id := range ids {
		if seen[id] {
			t.Fatal("実行IDが衝突しました")
		}
		seen[id] = true
		if r, err := store.Load(id); err != nil || r.Status != "valid" {
			t.Fatalf("並行保存した記録 = %+v、失敗 = %v", r, err)
		}
	}
	if len(seen) != count {
		t.Fatalf("保存件数 = %d、期待値 = %d", len(seen), count)
	}
	files, err := os.ReadDir(filepath.Join(dir, ".checkstamp/runs"))
	if err != nil || len(files) != count {
		t.Fatal("一時ファイルが残ったか、記録が失われています")
	}
}

func TestArgumentsHashPreservesBoundaries(t *testing.T) {
	groups := [][]string{nil, {""}, {"", ""}, {"a", "b"}, {"a b"}, {"ab"}, {"a", "", "b"}, {"日本語", `引用"と末尾\`}}
	seen := make(map[string]bool)
	for _, args := range groups {
		hash := record.HashArguments(args)
		if seen[hash] || len(hash) != 64 {
			t.Fatal("引数の境界を識別できません")
		}
		seen[hash] = true
	}
	if record.HashArguments(nil) != record.HashArguments([]string{}) {
		t.Fatal("引数なしの表現が一致しません")
	}
}

func TestBeforeSnapshotIsIndependentOfCaller(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	before.Entries[0].SHA256 = strings.Repeat("0", 64)
	after, err := input.Recollect(dir, before.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Complete(0, &after, false)
	if err != nil || result.Status != "valid" {
		t.Fatal("呼出し元の変更で保存済みの開始条件が変わりました")
	}
	if _, err := json.Marshal(result); err != nil {
		t.Fatal(err)
	}
}

func TestStorageLinksAreRejected(t *testing.T) {
	for _, component := range []string{".checkstamp", ".checkstamp/owner", ".checkstamp/runs", "record"} {
		t.Run(component, func(t *testing.T) {
			dir, store, before := setup(t)
			run := start(t, dir, store, before)
			store.Close()
			name := filepath.Join(dir, component)
			target := t.TempDir()
			if component == "record" {
				name = filepath.Join(dir, ".checkstamp/runs", run.ID()+".json")
			}
			if component == ".checkstamp/owner" || component == "record" {
				target = filepath.Join(target, "外部ファイル")
				content := []byte("checkstamp storage\nschema_version: 1\n")
				if component == "record" {
					var err error
					content, err = os.ReadFile(name)
					if err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(target, content, 0600); err != nil {
					t.Fatal(err)
				}
			}
			// この試験が作った対象だけを退避し、利用者の領域は操作しない。
			if err := os.Rename(name, name+"-saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, name); err != nil {
				t.Skipf("シンボリックリンクを作成できません: %v", err)
			}
			t.Cleanup(func() { os.Remove(name) })
			reader, err := record.OpenReadOnly(dir)
			if component == "record" {
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				if _, err := reader.Load(run.ID()); !errors.Is(err, record.ErrRead) {
					t.Fatalf("記録のリンクを拒否していません: %v", err)
				}
			} else if !errors.Is(err, record.ErrOwnership) {
				if reader != nil {
					reader.Close()
				}
				t.Fatalf("保存先のリンクを拒否していません: %v", err)
			}
		})
	}
}

func TestReplacementFailureDoesNotTruncateStartedRecord(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	name := filepath.Join(dir, ".checkstamp/runs", run.ID()+".json")
	original, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(name, 0600) })
	result, err := run.Complete(0, &before, false)
	if !errors.Is(err, record.ErrWrite) || result.Status != "unknown" || *result.ChildExitCode != 0 {
		t.Fatalf("置換失敗時の結果 = %+v、失敗 = %v", result, err)
	}
	if !errors.Is(err, record.ErrWriteFile) {
		t.Fatalf("記録ファイルの置換失敗を区別できません: %v", err)
	}
	retained, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(original, retained) {
		t.Fatal("置換の失敗で開始記録が破損しました")
	}
	if _, err := store.Load(run.ID()); !errors.Is(err, record.ErrIncomplete) {
		t.Fatal("置換に失敗した実行を成功扱いしています")
	}
}

func TestMovedStorageDoesNotReportValid(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	runs := filepath.Join(dir, ".checkstamp/runs")
	if err := os.Rename(runs, runs+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(runs, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Start("開始前の保存先交換", filepath.Join(dir, "検証.exe"), nil, before); !errors.Is(err, record.ErrWriteLocation) {
		t.Fatalf("開始記録の保存先の交換を区別できません: %v", err)
	}
	result, err := run.Complete(0, &before, false)
	if !errors.Is(err, record.ErrWrite) || result.Status != "unknown" {
		t.Fatalf("保存先の移動後に成功扱いしています: %s、%v", result.Status, err)
	}
	if _, err := store.Load(run.ID()); !errors.Is(err, record.ErrRead) {
		t.Fatal("移動前の保存先から記録を読み出しています")
	}
	saved := filepath.Join(runs+"-moved", run.ID()+".json")
	data, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"phase":"started"`)) {
		t.Fatal("移動した保存先へ完了記録を書き込んでいます")
	}
}

func TestStartFailureDoesNotLeaveEmptyRecord(t *testing.T) {
	t.Parallel()
	dir, store, before := setup(t)
	runs := filepath.Join(dir, ".checkstamp", "runs")
	const everyone = "*S-1-1-0"
	if err := exec.Command("icacls.exe", runs, "/deny", everyone+":(WD)").Run(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := exec.Command("icacls.exe", runs, "/remove:d", everyone).Run(); err != nil {
			t.Error(err)
		}
	})
	_, err := store.Start("作成拒否", filepath.Join(dir, "検証.exe"), nil, before)
	issue := record.StorageIssue("record_start_failed", "", err)
	if !errors.Is(err, record.ErrWriteFile) || issue.Operation != "create_record" || issue.Cause != "access_denied" || issue.OSError != 5 {
		t.Fatalf("作成拒否の診断が一致しません: err=%v issue=%+v", err, issue)
	}
	entries, err := os.ReadDir(runs)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("開始記録の作成失敗後にファイルが残っています: %d件", len(entries))
	}
}

func TestConcurrentRunsNeverExposeEmptyRecord(t *testing.T) {
	t.Parallel()
	dir, store, before := setup(t)
	runs := filepath.Join(dir, ".checkstamp", "runs")
	const count = 16
	done := make(chan struct{})
	observedEmpty := make(chan string, 1)
	var observer sync.WaitGroup
	observer.Add(1)
	go func() {
		defer observer.Done()
		for {
			entries, err := os.ReadDir(runs)
			if err == nil {
				for _, entry := range entries {
					if !strings.HasSuffix(entry.Name(), ".json") {
						continue
					}
					info, statErr := entry.Info()
					if statErr == nil && info.Size() == 0 {
						select {
						case observedEmpty <- entry.Name():
						default:
						}
						return
					}
				}
			}
			select {
			case <-done:
				return
			default:
			}
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run, err := store.Start("並行非空確認", filepath.Join(dir, "検証.exe"), nil, before)
			if err != nil {
				errs <- err
				return
			}
			if _, err := run.Complete(0, &before, false); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(done)
	observer.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	select {
	case name := <-observedEmpty:
		t.Fatalf("保存途中で0バイトの本番記録が観測されました: %s", name)
	default:
	}
	entries, err := os.ReadDir(runs)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != count {
		t.Fatalf("一時ファイルが残っているか件数が一致しません: got=%d want=%d", len(entries), count)
	}
}

func TestDurationMS(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	same := start
	later := start.Add(1234*time.Millisecond + 900*time.Microsecond)
	earlier := start.Add(-time.Millisecond)
	zero := time.Time{}

	if got := record.DurationMS(nil, &later); got != nil {
		t.Fatalf("開始日時なしがnilではありません: %v", *got)
	}
	if got := record.DurationMS(&start, nil); got != nil {
		t.Fatalf("終了日時なしがnilではありません: %v", *got)
	}
	if got := record.DurationMS(&zero, &later); got != nil {
		t.Fatalf("ゼロ開始日時がnilではありません: %v", *got)
	}
	if got := record.DurationMS(&start, &zero); got != nil {
		t.Fatalf("ゼロ終了日時がnilではありません: %v", *got)
	}
	if got := record.DurationMS(&start, &earlier); got != nil {
		t.Fatalf("時刻逆転がnilではありません: %v", *got)
	}
	if got := record.DurationMS(&start, &same); got == nil || *got != 0 {
		t.Fatalf("同時刻の所要時間が0ではありません: %v", got)
	}
	if got := record.DurationMS(&start, &later); got == nil || *got != 1234 {
		t.Fatalf("所要時間のミリ秒計算が一致しません: %v", got)
	}
}
