package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shouhon/checkstamp/internal/record"
)

func testReuseAndQuiet(t *testing.T, executable, helper string) {
	t.Run("inputs-fromで入力と除外を引き継ぎ再ハッシュする", func(t *testing.T) {
		dir := runDirectory(t)
		if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("追加前"), 0600); err != nil {
			t.Fatal(err)
		}
		// 1回目: 明示入力と除外を指定して実行。
		code, stdout, stderr := invokeRun(t, executable, dir, "run", "--label", "first", "--input", "src", "--input", "extra.txt", "--exclude", "**/__pycache__/**", "--json", "--", helper, "cache")
		if code != 0 {
			t.Fatalf("1回目の実行に失敗しました: %d %s", code, stderr)
		}
		first := decodeRun(t, stdout)
		if first.Status != "valid" {
			t.Fatalf("1回目の判定がvalidではありません: %s", first.Status)
		}

		// ファイルを変更してから、1回目のIDから入力・除外を引き継いで2回目を実行する。
		if err := os.WriteFile(filepath.Join(dir, "src", "変更"), []byte("2回目で更新"), 0600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "second", "--inputs-from", first.RunID, "--json", "--", helper, "cache")
		if code != 0 {
			t.Fatalf("2回目の実行に失敗しました: %d %s", code, stderr)
		}
		second := decodeRun(t, stdout)
		if second.RunID == first.RunID || second.Status != "valid" {
			t.Fatalf("新規記録の作成に失敗しました: first=%s second=%s status=%s", first.RunID, second.RunID, second.Status)
		}
		savedSecond := assertRunRecord(t, dir, second)
		if !slices.Equal(savedSecond.Before.Inputs, first.Before.Inputs) || !slices.Equal(savedSecond.Before.ExcludePatterns, first.Before.ExcludePatterns) {
			t.Fatalf("入力または除外条件を引き継げていません: %+v vs %+v", savedSecond.Before.Inputs, first.Before.Inputs)
		}
		// 1回目は変更によりstale、2回目は最新入力を再ハッシュしたためvalidであること。
		code1, _, _ := invokeRun(t, executable, dir, "status", first.RunID, "--json-summary")
		code2, _, _ := invokeRun(t, executable, dir, "status", second.RunID, "--json-summary")
		if code1 != 1 || code2 != 0 {
			t.Fatalf("再ハッシュによる独立した判定になりません: first=%d second=%d", code1, code2)
		}
		// 2回目のあとにキャッシュだけ更新してもvalid、ソース更新でstaleになること。
		if err := os.WriteFile(filepath.Join(dir, "src", "__pycache__", "sample.pyc"), []byte("cache2"), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _, _ := invokeRun(t, executable, dir, "status", second.RunID, "--json-summary"); code != 0 {
			t.Fatalf("引き継いだ除外条件がstatusで効いていません: %d", code)
		}
		if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("変更後"), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _, _ := invokeRun(t, executable, dir, "status", second.RunID, "--json-summary"); code != 1 {
			t.Fatalf("引き継いだ入力の変更がstaleになりません: %d", code)
		}
	})

	t.Run("inputs-fromと追加のinput・excludeの併用と失敗記録からの引き継ぎ", func(t *testing.T) {
		dir := runDirectory(t)
		if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("追加"), 0600); err != nil {
			t.Fatal(err)
		}
		// 失敗した記録を作成する。
		code, stdout, _ := invokeRun(t, executable, dir, "run", "--label", "failed-base", "--input", "src", "--json-summary", "--", helper, "exit", "2")
		if code != 2 {
			t.Fatalf("失敗記録の作成に失敗しました: %d", code)
		}
		base := decodeSummary(t, stdout)
		if base.Status != "failed" {
			t.Fatalf("記録の判定がfailedではありません: %s", base.Status)
		}
		// 失敗記録から引き継ぎ、追加の--inputと--excludeを併用して成功させる。
		code, stdout, stderr := invokeRun(t, executable, dir, "run", "--label", "added", "--inputs-from", base.RunID, "--input", "src", "--input", "extra.txt", "--exclude", "**/__pycache__/**", "--json", "--", helper, "cache")
		if code != 0 {
			t.Fatalf("併用実行に失敗しました: %d %s", code, stderr)
		}
		added := decodeRun(t, stdout)
		if added.Status != "valid" || !slices.Equal(added.Before.Inputs, []string{"extra.txt", "src"}) || !slices.Equal(added.Before.ExcludePatterns, []string{"**/__pycache__/**"}) {
			t.Fatalf("併用結果が一致しません: %+v", added.Before)
		}
		// 引き継いだ入力を除外すると64で引き継ぎ由来の説明になること。
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "bad-ex", "--inputs-from", base.RunID, "--exclude", "src", "--json-summary", "--", helper, "exit", "0")
		summary := decodeSummary(t, stdout)
		if code != 64 || summary.Status != "invalid_arguments" || len(summary.Issues) != 1 || !strings.Contains(summary.Issues[0].Description, "--inputs-from で引き継いだ入力") || !strings.Contains(stderr, "--inputs-from で引き継いだ入力") {
			t.Fatalf("引き継ぎ入力の除外拒否が一致しません: %d %+v %s", code, summary, stderr)
		}
		// 追加--inputが欠落している場合は「1番目の --input」と表示すること。
		code, stdout, _ = invokeRun(t, executable, dir, "run", "--label", "miss-extra", "--inputs-from", base.RunID, "--input", "missing.txt", "--json-summary", "--", helper, "exit", "0")
		summary = decodeSummary(t, stdout)
		if code != 125 || len(summary.Issues) != 1 || !strings.Contains(summary.Issues[0].Description, "1番目の --input の対象が存在しません") {
			t.Fatalf("追加入力の欠落番号が一致しません: %d %+v", code, summary)
		}
		// 引き継いだ入力自体が削除されている場合は引き継ぎ由来の説明になること。
		if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
			t.Fatal(err)
		}
		code, stdout, _ = invokeRun(t, executable, dir, "run", "--label", "miss-inherited", "--inputs-from", base.RunID, "--json-summary", "--", helper, "exit", "0")
		summary = decodeSummary(t, stdout)
		if code != 125 || len(summary.Issues) != 1 || !strings.Contains(summary.Issues[0].Description, "--inputs-from で引き継いだ入力の対象が存在しません") || strings.Contains(summary.Issues[0].Description, "1番目の --input") {
			t.Fatalf("引き継ぎ入力の欠落診断が一致しません: %d %+v", code, summary)
		}
	})

	t.Run("inputs-fromの形式1互換と不成立・不正IDの拒否", func(t *testing.T) {
		// 保存先未作成の作業ディレクトリでは.checkstampを作らず125を返す。
		emptyDir := runDirectory(t)
		missingID := "0123456789abcdef0123456789abcdef"
		code, stdout, _ := invokeRun(t, executable, emptyDir, "run", "--label", "no-store", "--inputs-from", missingID, "--json-summary", "--", helper, "exit", "0")
		summary := decodeSummary(t, stdout)
		if code != 125 || summary.Status != "unknown" || len(summary.Issues) != 1 || summary.Issues[0].Code != "inputs_from_unavailable" {
			t.Fatalf("保存先未作成の拒否が一致しません: %d %+v", code, summary)
		}
		if _, err := os.Stat(filepath.Join(emptyDir, ".checkstamp")); !os.IsNotExist(err) {
			t.Fatal("--inputs-from失敗時に.checkstampを作成しました")
		}

		// 不正なID・重複指定・不正なexcludeは64を返し生値を出さない。
		for _, args := range [][]string{
			{"run", "--label", "bad", "--inputs-from", runMarker, "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from", strings.ToUpper(missingID), "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from", missingID, "--inputs-from", missingID, "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from", missingID, "--exclude", "../bad", "--json-summary", "--", helper, "exit", "0"},
		} {
			code, stdout, stderr := invokeRun(t, executable, emptyDir, args...)
			summary := decodeSummary(t, stdout)
			if code != 64 || summary.Status != "invalid_arguments" || strings.Contains(stdout, runMarker) || strings.Contains(stderr, runMarker) {
				t.Fatalf("不正引数の拒否が一致しません: %v -> %d %s %s", args, code, stdout, stderr)
			}
		}

		// 正常記録をベースに、形式1・未完了・破損・未知形式・不存在・別作業ディレクトリを検査する。
		dir := runDirectory(t)
		code, stdout, _ = invokeRun(t, executable, dir, "run", "--label", "seed", "--input", "src", "--json-summary", "--", helper, "exit", "0")
		if code != 0 {
			t.Fatalf("基準記録の作成に失敗しました: %d", code)
		}
		seedID := decodeSummary(t, stdout).RunID
		rawPath := filepath.Join(dir, ".checkstamp", "runs", seedID+".json")
		rawBytes, err := os.ReadFile(rawPath)
		if err != nil {
			t.Fatal(err)
		}

		// 形式1の記録へ書き換えた別IDから引き継げること。
		var v1 map[string]any
		if err := json.Unmarshal(rawBytes, &v1); err != nil {
			t.Fatal(err)
		}
		v1ID := "11111111111111111111111111111111"
		v1["schema_version"] = 1
		v1["run_id"] = v1ID
		delete(v1["before"].(map[string]any), "exclude_patterns")
		delete(v1["after"].(map[string]any), "exclude_patterns")
		v1Data, err := json.Marshal(v1)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".checkstamp", "runs", v1ID+".json"), v1Data, 0600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := invokeRun(t, executable, dir, "run", "--label", "from-v1", "--inputs-from", v1ID, "--json", "--", helper, "exit", "0")
		if code != 0 {
			t.Fatalf("形式1からの引き継ぎに失敗しました: %d %s", code, stderr)
		}
		fromV1 := decodeRun(t, stdout)
		if fromV1.Status != "valid" || !slices.Equal(fromV1.Before.Inputs, []string{"src"}) || len(fromV1.Before.ExcludePatterns) != 0 {
			t.Fatalf("形式1引き継ぎの内容が一致しません: %+v", fromV1.Before)
		}

		// 未完了・破損・未知形式・不存在はすべて125で拒否し子を起動しない。
		corruptID := "22222222222222222222222222222222"
		if err := os.WriteFile(filepath.Join(dir, ".checkstamp", "runs", corruptID+".json"), []byte("{broken"), 0600); err != nil {
			t.Fatal(err)
		}
		schemaID := "33333333333333333333333333333333"
		var future map[string]any
		_ = json.Unmarshal(rawBytes, &future)
		future["schema_version"] = 99
		future["run_id"] = schemaID
		futureData, _ := json.Marshal(future)
		if err := os.WriteFile(filepath.Join(dir, ".checkstamp", "runs", schemaID+".json"), futureData, 0600); err != nil {
			t.Fatal(err)
		}
		incompleteID := "44444444444444444444444444444444"
		var inc map[string]any
		_ = json.Unmarshal(rawBytes, &inc)
		inc["run_id"] = incompleteID
		inc["phase"] = "started"
		inc["status"] = "unknown"
		inc["finished_at"] = nil
		inc["child_exit_code"] = nil
		inc["after"] = nil
		inc["changes"] = []any{}
		inc["issues"] = []map[string]string{{"code": "incomplete", "description": "実行の完了が記録されていません。"}}
		incData, _ := json.Marshal(inc)
		if err := os.WriteFile(filepath.Join(dir, ".checkstamp", "runs", incompleteID+".json"), incData, 0600); err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			id      string
			snippet string
		}{
			{missingID, "読み取れませんでした"},
			{corruptID, "破損"},
			{schemaID, "対応していません"},
			{incompleteID, "未完了"},
		} {
			// 子が起動するとsrc/追加を作るchangeコマンドを渡し、未起動も検証する。
			code, stdout, _ := invokeRun(t, executable, dir, "run", "--label", "ng", "--inputs-from", tc.id, "--json-summary", "--", helper, "change", "0")
			summary := decodeSummary(t, stdout)
			if code != 125 || summary.Status != "unknown" || len(summary.Issues) != 1 || summary.Issues[0].Code != "inputs_from_unavailable" || !strings.Contains(summary.Issues[0].Description, tc.snippet) {
				t.Fatalf("不成立記録(%s)の拒否が一致しません: %d %+v", tc.id, code, summary)
			}
			if _, err := os.Stat(filepath.Join(dir, "src", "追加")); !os.IsNotExist(err) {
				t.Fatalf("不成立記録(%s)で子プロセスが起動されました", tc.id)
			}
		}
	})

	t.Run("quiet-on-passとtail-on-failの成功時抑制と失敗時末尾表示", func(t *testing.T) {
		dir := runDirectory(t)
		// 成功時: 100行出力しても--quiet-on-pass / --tail-on-failでは子出力を抑える。
		for _, extra := range [][]string{
			{"--quiet-on-pass", "--json-summary"},
			{"--tail-on-fail", "5", "--json-summary"},
			{"--quiet-on-pass", "--tail-on-fail", "5", "--json-summary"},
			{"--quiet-on-pass"},
		} {
			args := append([]string{"run", "--label", "pass", "--input", "src"}, extra...)
			args = append(args, "--", helper, "lines", "100", "0")
			code, stdout, stderr := invokeRun(t, executable, dir, args...)
			if code != 0 || strings.Contains(stdout, "line-") || strings.Contains(stderr, "line-") {
				t.Fatalf("成功時に子出力が抑えられていません(%v): code=%d stdout=%q stderr=%q", extra, code, stdout, stderr)
			}
			if slices.Contains(extra, "--json-summary") {
				summary := decodeSummary(t, stdout)
				if summary.Status != "valid" || summary.RunID == "" || summary.ChildExitCode == nil || *summary.ChildExitCode != 0 {
					t.Fatalf("成功時の要約が一致しません: %+v", summary)
				}
			} else if stdout != "" || !strings.Contains(stderr, "判定: valid") {
				t.Fatalf("通常表示の成功時出力が一致しません: stdout=%q stderr=%q", stdout, stderr)
			}
		}

		// 失敗時（--quiet-on-pass単独: 既定80行）: 120行のうち末尾80行(0041..0120)のみ標準エラーへ返す。
		code, stdout, stderr := invokeRun(t, executable, dir, "run", "--label", "fail80", "--input", "src", "--quiet-on-pass", "--json-summary", "--", helper, "lines", "120", "7")
		summary := decodeSummary(t, stdout)
		if code != 7 || summary.Status != "failed" || summary.ChildExitCode == nil || *summary.ChildExitCode != 7 {
			t.Fatalf("失敗時の要約が一致しません: %d %+v", code, summary)
		}
		if !strings.Contains(stderr, "末尾の一部だけを表示しました") || strings.Contains(stderr, "line-0040") || !strings.Contains(stderr, "line-0041") || !strings.Contains(stderr, "line-0120") {
			t.Fatalf("既定80行の末尾表示が一致しません: %s", stderr)
		}

		// 失敗時（--tail-on-fail 5 + 機密目印）: 末尾5行だけ標準エラーへ返し、JSONと保存記録には含めない。
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "fail5", "--input", "src", "--tail-on-fail", "5", "--json", "--", helper, "lines", "20", "2", "secret")
		if code != 2 {
			t.Fatalf("終了コードが維持されません: %d", code)
		}
		res := decodeRun(t, stdout)
		assertRunRecord(t, dir, res)
		if !strings.Contains(stderr, "末尾の一部だけを表示しました") || strings.Contains(stderr, "line-0015") || !strings.Contains(stderr, "line-0016") || !strings.Contains(stderr, "line-0020-"+runMarker) {
			t.Fatalf("末尾5行の表示が一致しません: %s", stderr)
		}

		// 失敗時でも指定行数以内なら省略通知を出さず全行返す。
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "fail-short", "--input", "src", "--tail-on-fail", "10", "--json-summary", "--", helper, "lines", "3", "4")
		if code != 4 || decodeSummary(t, stdout).Status != "failed" || strings.Contains(stderr, "末尾の一部だけを表示しました") || !strings.Contains(stderr, "line-0001") || !strings.Contains(stderr, "line-0003") {
			t.Fatalf("行数以内の失敗表示が一致しません: %d %s", code, stderr)
		}

		// 16MiBの大量出力: 成功時は0出力、失敗時は256KiB上限内の末尾だけ返しJSON契約を維持する。
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "vol-pass", "--input", "src", "--quiet-on-pass", "--json-summary", "--", helper, "volume")
		if code != 0 || decodeSummary(t, stdout).Status != "valid" || len(stderr) > 1024 {
			t.Fatalf("16MiB成功時の出力抑制が一致しません: code=%d stderrLen=%d", code, len(stderr))
		}
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "vol-fail", "--input", "src", "--tail-on-fail", "5", "--json-summary", "--", helper, "volume-fail")
		if code != 3 || decodeSummary(t, stdout).Status != "failed" || !strings.Contains(stderr, "末尾の一部だけを表示しました") || !strings.Contains(stderr, "FINAL-LINE-AFTER-16MIB") || len(stderr) > 300*1024 {
			t.Fatalf("16MiB失敗時の上限付き末尾表示が一致しません: code=%d stderrLen=%d", code, len(stderr))
		}

		// 不正なオプション指定は64で生値を漏らさない。
		for _, bad := range [][]string{
			{"--tail-on-fail", "0"},
			{"--tail-on-fail", "1001"},
			{"--tail-on-fail", "-1"},
			{"--tail-on-fail", "+5"},
			{"--tail-on-fail", runMarker},
			{"--tail-on-fail"},
			{"--quiet-on-pass", "--quiet-on-pass"},
			{"--tail-on-fail", "5", "--tail-on-fail", "10"},
		} {
			args := append([]string{"run", "--label", "bad", "--input", "src"}, bad...)
			args = append(args, "--json-summary", "--", helper, "exit", "0")
			code, stdout, stderr := invokeRun(t, executable, dir, args...)
			summary := decodeSummary(t, stdout)
			if code != 64 || summary.Status != "invalid_arguments" || strings.Contains(stdout, runMarker) || strings.Contains(stderr, runMarker) {
				t.Fatalf("不正オプションが64になりません(%v): %d %s %s", bad, code, stdout, stderr)
			}
		}
	})

	t.Run("quiet-on-pass中の中断で直前までの出力を返し子孫を残さない", func(t *testing.T) {
		dir := runDirectory(t)
		code, stdout, stderr := invokeRun(t, helper, dir, "console", "cli.pid", "ctrl-c", executable, "run", "--label", "interrupt-quiet", "--input", "src", "--quiet-on-pass", "--tail-on-fail", "20", "--json-summary", "--", helper, "tree")
		summary := decodeSummary(t, stdout)
		if code != 2 || summary.Status != "interrupted" || !strings.Contains(stderr, "tree-started-line") {
			t.Fatalf("中断時の末尾出力または判定が一致しません: code=%d summary=%+v stderr=%s", code, summary, stderr)
		}
		if err := os.WriteFile(filepath.Join(dir, "src", "変更"), []byte("解放確認"), 0600); err != nil {
			t.Fatalf("中断後に孫プロセスが入力を保持しています: %v", err)
		}
		data, err := os.ReadFile(filepath.Join(dir, ".checkstamp", "runs", summary.RunID+".json"))
		if err != nil || bytes.Contains(data, []byte("tree-started-line")) {
			t.Fatal("保存記録を確認できないか、子出力が記録へ混入しています")
		}
	})

	t.Run("inputs-fromとquiet-on-passの組み合わせ", func(t *testing.T) {
		dir := runDirectory(t)
		code, stdout, _ := invokeRun(t, executable, dir, "run", "--label", "first", "--input", "src", "--exclude", "**/__pycache__/**", "--quiet-on-pass", "--json-summary", "--", helper, "cache")
		if code != 0 {
			t.Fatalf("1回目に失敗しました: %d", code)
		}
		first := decodeSummary(t, stdout)
		code, stdout, stderr := invokeRun(t, executable, dir, "run", "--label", "second", "--inputs-from", first.RunID, "--tail-on-fail", "10", "--json-summary", "--", helper, "lines", "50", "0")
		if code != 0 || strings.Contains(stderr, "line-") {
			t.Fatalf("併用成功時に失敗または出力漏れがありました: %d %s", code, stderr)
		}
		second := decodeSummary(t, stdout)
		if second.Status != "valid" || second.RunID == first.RunID {
			t.Fatalf("併用結果が一致しません: %+v", second)
		}
		store, err := record.OpenReadOnly(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		saved, err := store.Load(second.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(saved.Before.Inputs, []string{"src"}) || !slices.Equal(saved.Before.ExcludePatterns, []string{"**/__pycache__/**"}) {
			t.Fatalf("併用時に保存された条件が一致しません: %+v", saved.Before)
		}
	})

	t.Run("inputs-from-labelで最新完了記録を引き継ぎ不成立時はフォールバックしない", func(t *testing.T) {
		// 保存先未作成では.checkstampを作らず125を返す。
		emptyDir := runDirectory(t)
		code, stdout, _ := invokeRun(t, executable, emptyDir, "run", "--label", "recheck", "--inputs-from-label", "required", "--json-summary", "--", helper, "exit", "0")
		summary := decodeSummary(t, stdout)
		if code != 125 || summary.Status != "unknown" || summary.DurationMS != nil || len(summary.Issues) != 1 || summary.Issues[0].Code != "inputs_from_unavailable" {
			t.Fatalf("保存先未作成の拒否が一致しません: %d %+v", code, summary)
		}
		if _, err := os.Stat(filepath.Join(emptyDir, ".checkstamp")); !os.IsNotExist(err) {
			t.Fatal("--inputs-from-label失敗時に.checkstampを作成しました")
		}

		// 不正な引数（同時指定・重複・空・空白・--始まり・不正exclude）は64で生値を漏らさない。
		missingID := "0123456789abcdef0123456789abcdef"
		for _, args := range [][]string{
			{"run", "--label", "bad", "--inputs-from", missingID, "--inputs-from-label", "required", "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from-label", "a", "--inputs-from-label", "b", "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from-label", "", "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from-label", "   ", "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from-label", "--" + runMarker, "--json-summary", "--", helper, "exit", "0"},
			{"run", "--label", "bad", "--inputs-from-label", "required", "--exclude", "../bad", "--json-summary", "--", helper, "exit", "0"},
		} {
			code, stdout, stderr := invokeRun(t, executable, emptyDir, args...)
			summary := decodeSummary(t, stdout)
			if code != 64 || summary.Status != "invalid_arguments" || summary.DurationMS != nil || strings.Contains(stdout, runMarker) || strings.Contains(stderr, runMarker) {
				t.Fatalf("不正引数の拒否が一致しません: %v -> %d %s %s", args, code, stdout, stderr)
			}
		}

		// 正常記録を作成し、同じラベルの最新記録から入力・除外を引き継ぐ。
		dir := runDirectory(t)
		if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("初期"), 0600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := invokeRun(t, executable, dir, "run", "--label", "required", "--input", "src", "--json-summary", "--", helper, "exit", "0")
		if code != 0 {
			t.Fatalf("1回目の実行に失敗しました: %d %s", code, stderr)
		}
		first := decodeSummary(t, stdout)
		if first.DurationMS == nil || *first.DurationMS < 0 {
			t.Fatalf("完了実行のduration_msが取得できません: %+v", first)
		}
		// 2回目はextra.txtと除外条件を追加した同じラベルの新しい完了記録を作る。
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "required", "--input", "src", "--input", "extra.txt", "--exclude", "**/__pycache__/**", "--json", "--", helper, "cache")
		if code != 0 {
			t.Fatalf("2回目の実行に失敗しました: %d %s", code, stderr)
		}
		second := decodeRun(t, stdout)
		if second.DurationMS == nil || *second.DurationMS < 0 {
			t.Fatalf("詳細JSONのduration_msが取得できません: %+v", second)
		}

		// extra.txtを更新してから--inputs-from-labelで再実行し、最新の2回目から引き継いで再ハッシュする。
		if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("更新後"), 0600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "required", "--inputs-from-label", "required", "--json", "--", helper, "cache")
		if code != 0 {
			t.Fatalf("--inputs-from-labelでの実行に失敗しました: %d %s", code, stderr)
		}
		third := decodeRun(t, stdout)
		if third.RunID == second.RunID || third.Status != "valid" || !slices.Equal(third.Before.Inputs, []string{"extra.txt", "src"}) || !slices.Equal(third.Before.ExcludePatterns, []string{"**/__pycache__/**"}) {
			t.Fatalf("最新記録からの引き継ぎが一致しません: %+v", third.Before)
		}
		// 2回目はstale、3回目は再ハッシュ済みでvalid、かつstatusのduration_msも取得できる。
		code2, out2, _ := invokeRun(t, executable, dir, "status", second.RunID, "--json-summary")
		code3, out3, _ := invokeRun(t, executable, dir, "status", third.RunID, "--json-summary")
		s2, s3 := decodeSummary(t, out2), decodeSummary(t, out3)
		if code2 != 1 || s2.Status != "stale" || s2.DurationMS == nil || *s2.DurationMS < 0 || code3 != 0 || s3.Status != "valid" || s3.DurationMS == nil || *s3.DurationMS < 0 {
			t.Fatalf("statusの判定またはduration_msが一致しません: s2=(%d,%+v) s3=(%d,%+v)", code2, s2, code3, s3)
		}
		// 複数IDのstatusでも各要素にduration_msが含まれること。
		codeM, outM, _ := invokeRun(t, executable, dir, "status", second.RunID, third.RunID, "--json-summary")
		var multi struct {
			Status string          `json:"status"`
			Runs   []summaryOutput `json:"runs"`
		}
		if err := json.Unmarshal([]byte(outM), &multi); err != nil {
			t.Fatal(err)
		}
		if codeM != 1 || multi.Status != "stale" || len(multi.Runs) != 2 || multi.Runs[0].DurationMS == nil || multi.Runs[1].DurationMS == nil {
			t.Fatalf("複数IDのduration_msが一致しません: %d %+v", codeM, multi)
		}

		// 引き継ぎ入力の除外拒否は64で--inputs-from-label由来の説明になること。
		code, stdout, stderr = invokeRun(t, executable, dir, "run", "--label", "ng-ex", "--inputs-from-label", "required", "--exclude", "src", "--json-summary", "--", helper, "exit", "0")
		summary = decodeSummary(t, stdout)
		if code != 64 || summary.Status != "invalid_arguments" || !strings.Contains(summary.Issues[0].Description, "--inputs-from-label で引き継いだ入力") || !strings.Contains(stderr, "--inputs-from-label で引き継いだ入力") {
			t.Fatalf("引き継ぎ入力の除外説明が一致しません: %d %+v %s", code, summary, stderr)
		}

		// 大文字小文字の異なるラベルは一致せず125で停止する。
		code, stdout, _ = invokeRun(t, executable, dir, "run", "--label", "case-ng", "--inputs-from-label", "Required", "--json-summary", "--", helper, "change", "0")
		summary = decodeSummary(t, stdout)
		if code != 125 || summary.Issues[0].Code != "inputs_from_unavailable" || !strings.Contains(summary.Issues[0].Description, "見つかりませんでした") {
			t.Fatalf("ラベル不一致の拒否が一致しません: %d %+v", code, summary)
		}
		if _, err := os.Stat(filepath.Join(dir, "src", "追加")); !os.IsNotExist(err) {
			t.Fatal("ラベル不一致時に子プロセスが起動されました")
		}

		// 最新記録が未完了の場合は古い完了記録へフォールバックせず125で停止する。
		rawBytes, err := os.ReadFile(filepath.Join(dir, ".checkstamp", "runs", third.RunID+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var inc map[string]any
		if err := json.Unmarshal(rawBytes, &inc); err != nil {
			t.Fatal(err)
		}
		incID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		inc["run_id"] = incID
		inc["started_at"] = "2099-01-01T00:00:00Z"
		inc["phase"] = "started"
		inc["status"] = "unknown"
		inc["finished_at"] = nil
		inc["child_exit_code"] = nil
		inc["after"] = nil
		inc["changes"] = []any{}
		inc["issues"] = []map[string]string{{"code": "incomplete", "description": "実行の完了が記録されていません。"}}
		incData, _ := json.Marshal(inc)
		incPath := filepath.Join(dir, ".checkstamp", "runs", incID+".json")
		if err := os.WriteFile(incPath, incData, 0600); err != nil {
			t.Fatal(err)
		}
		// 未完了記録のstatusはduration_msがnullであること。
		codeInc, outInc, _ := invokeRun(t, executable, dir, "status", incID, "--json-summary")
		if codeInc != 2 || decodeSummary(t, outInc).DurationMS != nil {
			t.Fatalf("未完了記録のstatusでduration_msがnullではありません: %d %s", codeInc, outInc)
		}
		code, stdout, _ = invokeRun(t, executable, dir, "run", "--label", "ng-inc", "--inputs-from-label", "required", "--json-summary", "--", helper, "change", "0")
		summary = decodeSummary(t, stdout)
		if code != 125 || summary.Issues[0].Code != "inputs_from_unavailable" || !strings.Contains(summary.Issues[0].Description, "未完了") {
			t.Fatalf("最新未完了時の拒否が一致しません: %d %+v", code, summary)
		}
		if _, err := os.Stat(filepath.Join(dir, "src", "追加")); !os.IsNotExist(err) {
			t.Fatal("最新未完了時に子プロセスが起動されました")
		}
		if err := os.Remove(incPath); err != nil {
			t.Fatal(err)
		}

		// 破損ファイルがある場合は古い記録へフォールバックせず125で停止する。
		corruptPath := filepath.Join(dir, ".checkstamp", "runs", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.json")
		if err := os.WriteFile(corruptPath, []byte(""), 0600); err != nil {
			t.Fatal(err)
		}
		code, stdout, _ = invokeRun(t, executable, dir, "run", "--label", "ng-corrupt", "--inputs-from-label", "required", "--json-summary", "--", helper, "change", "0")
		summary = decodeSummary(t, stdout)
		if code != 125 || summary.Issues[0].Code != "inputs_from_unavailable" || !strings.Contains(summary.Issues[0].Description, "安全に特定できません") {
			t.Fatalf("破損記録存在時の拒否が一致しません: %d %+v", code, summary)
		}
		if _, err := os.Stat(filepath.Join(dir, "src", "追加")); !os.IsNotExist(err) {
			t.Fatal("破損記録存在時に子プロセスが起動されました")
		}
	})
}
