package record_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shouhon/checkstamp/internal/record"
)

func TestListTemporaryFilesAndStoreIdentity(t *testing.T) {
	dir, store, before := setup(t)
	run := start(t, dir, store, before)
	if _, err := run.Complete(0, &before, false); err != nil {
		t.Fatal(err)
	}
	// 正規の保存用一時ファイルだけを無視し、名前の異常を空の履歴にしない。
	temporary := "." + run.ID() + "-" + strings.Repeat("a", 32) + ".tmp"
	if err := os.WriteFile(filepath.Join(dir, ".checkstamp/runs", temporary), []byte("書込途中"), 0600); err != nil {
		t.Fatal(err)
	}
	listing, err := store.List("", 1)
	if err != nil || len(listing.Runs) != 1 || listing.Runs[0].RunID != run.ID() || listing.UnavailableCount != 0 || listing.HasMore {
		t.Fatalf("保存用一時ファイルを履歴に含めています: %+v %v", listing, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".checkstamp/runs", "不明な名前.tmp"), []byte("検証用"), 0600); err != nil {
		t.Fatal(err)
	}
	listing, err = store.List("", 1)
	if err != nil || listing.UnavailableCount != 1 || len(listing.Runs) != 1 {
		t.Fatal("名前の異常を読取不成立として数えていません")
	}
	if _, err := store.List("", 0); !errors.Is(err, record.ErrRead) {
		t.Fatal("無効な制限を成功にしています")
	}
	runs := filepath.Join(dir, ".checkstamp/runs")
	if err := os.Rename(runs, runs+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(runs, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List("", 1); !errors.Is(err, record.ErrRead) {
		t.Fatal("移動した保存先を元の保存先として読み取っています")
	}
	if _, err := record.OpenReadOnly(t.TempDir()); !errors.Is(err, record.ErrNoStorage) {
		t.Fatal("保存先未作成を別用途の保存先と区別していません")
	}
}

func TestLatestByLabel(t *testing.T) {
	t.Parallel()
	rewriteTimes := func(t *testing.T, dir, id string, started time.Time, finished *time.Time) {
		t.Helper()
		name := filepath.Join(dir, ".checkstamp", "runs", id+".json")
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var saved record.Record
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		saved.StartedAt = started
		saved.FinishedAt = finished
		updated, err := json.Marshal(saved)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, updated, 0600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("最新完了の取得と大文字小文字区別と別ラベル未完了の無視", func(t *testing.T) {
		dir, store, before := setup(t)
		base := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)

		// 同じラベルの古い未完了と古い完了、最新完了を作成する。
		oldInc, err := store.Start("unit", filepath.Join(dir, "検証.exe"), nil, before)
		if err != nil {
			t.Fatal(err)
		}
		rewriteTimes(t, dir, oldInc.ID(), base, nil)

		oldDone, err := store.Start("unit", filepath.Join(dir, "検証.exe"), nil, before)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := oldDone.Complete(0, &before, false); err != nil {
			t.Fatal(err)
		}
		oldFin := base.Add(2*time.Second + 500*time.Millisecond)
		rewriteTimes(t, dir, oldDone.ID(), base.Add(time.Second), &oldFin)

		newest, err := store.Start("unit", filepath.Join(dir, "検証.exe"), nil, before)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := newest.Complete(1, &before, false); err != nil {
			t.Fatal(err)
		}
		newFin := base.Add(10*time.Second + 250*time.Millisecond)
		rewriteTimes(t, dir, newest.ID(), base.Add(10*time.Second), &newFin)

		// 大文字違いのラベルと別ラベルの最新未完了を追加する。
		otherCase, err := store.Start("Unit", filepath.Join(dir, "検証.exe"), nil, before)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := otherCase.Complete(0, &before, false); err != nil {
			t.Fatal(err)
		}
		otherFin := base.Add(21 * time.Second)
		rewriteTimes(t, dir, otherCase.ID(), base.Add(20*time.Second), &otherFin)

		otherInc, err := store.Start("lint", filepath.Join(dir, "検証.exe"), nil, before)
		if err != nil {
			t.Fatal(err)
		}
		rewriteTimes(t, dir, otherInc.ID(), base.Add(30*time.Second), nil)

		// 正規の一時ファイルは無視する。
		tmp := "." + newest.ID() + "-" + strings.Repeat("b", 32) + ".tmp"
		if err := os.WriteFile(filepath.Join(dir, ".checkstamp", "runs", tmp), []byte("書込途中"), 0600); err != nil {
			t.Fatal(err)
		}

		reader, err := record.OpenReadOnly(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()

		got, err := reader.LatestByLabel("unit")
		if err != nil || got.RunID != newest.ID() {
			t.Fatalf("最新完了記録を取得できません: got=%s want=%s err=%v", got.RunID, newest.ID(), err)
		}
		if _, err := reader.LatestByLabel("missing"); !errors.Is(err, record.ErrLabelNotFound) {
			t.Fatalf("存在しないラベルでErrLabelNotFoundになりません: %v", err)
		}

		listing, err := reader.List("unit", 10)
		if err != nil || len(listing.Runs) != 3 {
			t.Fatalf("一覧取得に失敗しました: %+v %v", listing, err)
		}
		if listing.Runs[0].DurationMS == nil || *listing.Runs[0].DurationMS != 250 {
			t.Fatalf("最新記録のduration_msが一致しません: %+v", listing.Runs[0])
		}
		if listing.Runs[1].DurationMS == nil || *listing.Runs[1].DurationMS != 1500 {
			t.Fatalf("2件目のduration_msが一致しません: %+v", listing.Runs[1])
		}
		if listing.Runs[2].DurationMS != nil {
			t.Fatalf("未完了記録のduration_msがnilではありません: %+v", listing.Runs[2])
		}
	})

	t.Run("最新が未完了なら古い完了記録へフォールバックしない", func(t *testing.T) {
		dir, store, before := setup(t)
		base := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)

		done, err := store.Start("unit", filepath.Join(dir, "検証.exe"), nil, before)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := done.Complete(0, &before, false); err != nil {
			t.Fatal(err)
		}
		fin := base.Add(time.Second)
		rewriteTimes(t, dir, done.ID(), base, &fin)

		inc, err := store.Start("unit", filepath.Join(dir, "検証.exe"), nil, before)
		if err != nil {
			t.Fatal(err)
		}
		rewriteTimes(t, dir, inc.ID(), base.Add(5*time.Second), nil)

		reader, err := record.OpenReadOnly(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		if _, err := reader.LatestByLabel("unit"); !errors.Is(err, record.ErrIncomplete) {
			t.Fatalf("最新未完了でErrIncompleteになりません: %v", err)
		}

		// 同時刻でも未完了があれば安全側でErrIncompleteを返す。
		rewriteTimes(t, dir, inc.ID(), base, nil)
		if _, err := reader.LatestByLabel("unit"); !errors.Is(err, record.ErrIncomplete) {
			t.Fatalf("同時刻未完了でErrIncompleteになりません: %v", err)
		}
	})

	t.Run("破損・未知形式・名前不正・読取不能があるとフォールバックせず停止する", func(t *testing.T) {
		for _, kind := range []string{"破損", "未知形式", "名前不正", "読取不能"} {
			t.Run(kind, func(t *testing.T) {
				dir, store, before := setup(t)
				done, err := store.Start("unit", filepath.Join(dir, "検証.exe"), nil, before)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := done.Complete(0, &before, false); err != nil {
					t.Fatal(err)
				}
				runsDir := filepath.Join(dir, ".checkstamp", "runs")
				var lock syscall.Handle
				switch kind {
				case "破損":
					if err := os.WriteFile(filepath.Join(runsDir, strings.Repeat("1", 32)+".json"), []byte(""), 0600); err != nil {
						t.Fatal(err)
					}
				case "未知形式":
					data, err := os.ReadFile(filepath.Join(runsDir, done.ID()+".json"))
					if err != nil {
						t.Fatal(err)
					}
					future := strings.Replace(string(data), `"schema_version":2`, `"schema_version":99`, 1)
					future = strings.Replace(future, done.ID(), strings.Repeat("2", 32), 1)
					if err := os.WriteFile(filepath.Join(runsDir, strings.Repeat("2", 32)+".json"), []byte(future), 0600); err != nil {
						t.Fatal(err)
					}
				case "名前不正":
					if err := os.WriteFile(filepath.Join(runsDir, "invalid.json"), []byte("{}"), 0600); err != nil {
						t.Fatal(err)
					}
				case "読取不能":
					other, err := store.Start("other", filepath.Join(dir, "検証.exe"), nil, before)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := other.Complete(0, &before, false); err != nil {
						t.Fatal(err)
					}
					lockedPath := filepath.Join(runsDir, other.ID()+".json")
					namePtr, err := syscall.UTF16PtrFromString(lockedPath)
					if err != nil {
						t.Fatal(err)
					}
					lock, err = syscall.CreateFile(namePtr, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
					if err != nil {
						t.Fatal(err)
					}
					defer syscall.CloseHandle(lock)
				}
				reader, err := record.OpenReadOnly(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				_, err = reader.LatestByLabel("unit")
				if !errors.Is(err, record.ErrLatestAmbiguous) {
					t.Fatalf("%sでErrLatestAmbiguousになりません: %v", kind, err)
				}
				if kind == "読取不能" {
					issue := record.StorageIssue("inputs_from_unavailable", "", err)
					if issue.Operation != "read_record" || issue.Cause != "sharing_violation" || issue.OSError != 32 {
						t.Fatalf("読取不能の診断詳細を引き継げていません: %+v", issue)
					}
				}
			})
		}
	})
}
