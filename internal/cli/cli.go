// Package cli は、日本語の案内とCLIの終了コードを扱う。
package cli

import (
	"fmt"
	"io"

	"github.com/shouhon/checkstamp/internal/version"
)

const helpText = `checkstamp - 検証結果と指定した入力の状態を結び付けるCLI

検証コマンドを run で実行・記録し、現在の入力を status で照合できます。

使い方:
  checkstamp --help
  checkstamp --version
  checkstamp list [--label <名前>] [--limit <件数>] [--json-summary]
  checkstamp status <実行ID> [<実行ID> ...] [--json | --json-summary | --json-changes]
  checkstamp run --label <名前> [--inputs-from <実行ID> | --inputs-from-label <ラベル>] [--input <対象> ...] [--exclude <パターン> ...] [--quiet-on-pass] [--tail-on-fail <行数>] [--json | --json-summary | --json-changes] -- <コマンド> [引数...]
  checkstamp <run | status | list> --help / -h

保存済みの実行IDを探す:
  list は保存時の短い情報だけを、開始日時の新しい順に返します。
  --label は完全一致、--limit は1～1000件（既定20件）です。
  読取不能で日時が不明の記録を先に表示します。同時刻は実行IDの昇順です。
  現在の有効性は status <実行ID> で確認してください。
  終了コードは0が一覧読取完了、2が未完了・読取不能など、64が引数エラーです。

入力の明示的な除外:
  --exclude は作業ディレクトリ基準の / 区切りで指定します。複数指定できます。
  *・?・文字クラスは1階層内、構成要素全体の ** は0階層以上に一致します。
  大文字小文字を区別せず、一致したディレクトリ全体を除外します。
  例: --input src --exclude '**/__pycache__/**'
  明示した --input 自身やその祖先の除外、不正なパターンは拒否します。
  除外した木は探索しません。探索する項目のリンク・再解析ポイントは拒否します。
  status は記録した条件を使い、除外の追加や変更は受け付けません。

run の終了コードと出力:
  起動後は子プロセスの終了コードをそのまま返します。
  起動前の失敗・起動不能は125、引数の誤りは64です。
  通常は子の出力先を保ち、実行IDと判定を標準エラーへ出します。
  --json は子の両出力を標準エラーへ流し、標準出力へ結果JSON1件を出します。
  --json-summary は同じ出力先で、入力一覧や差分の明細を含めない短いJSON1件を出します。
  --json-changes は同じ出力先で、要約と変更の明細だけをJSON1件で返します。
  --inputs-from <実行ID> / --inputs-from-label <ラベル> で完了済み記録の入力・除外指定を引き継ぎ、現在の入力を再ハッシュできます。
  --quiet-on-pass / --tail-on-fail <行数> は成功時に子の出力を抑え、失敗・中断時だけ末尾を標準エラーへ表示します。
  実行ファイル（.exe / .com）を直接起動します。スクリプトは明示的にpwshなどへ渡してください。
  Ctrl+C / Ctrl+Breakで中断を通知し、2秒後または再度の中断で子孫を終了します。
  起動後の記録失敗でも終了コードを変えません。記録の成立はstatusで確認してください。

status の終了コード:
  0: valid（指定範囲で有効）
  1: stale / failed / unstable / interrupted
  2: unknown（未完了・破損・未対応・読取不能など）
  64: 引数の誤り
  同じ作業ディレクトリから照合します。再実行や記録の書換えは行いません。
  --json は結果JSONオブジェクト1件を標準出力へ出します。
  --json-summary は実行ID、判定、子の終了コード、所要時間（duration_ms）、変更件数、問題を短いJSONで返します。
  --json-changes は要約に changes（実行前後）と current_changes（現在）を加えます。
  確認済みで変更がなければ []、未確認なら null です。runの現在差分は常にnullです。
  変更件数は実行前後と現在を分け、未確認の件数・終了コード・所要時間はnullです。
  JSONモードは併用・重複できません。runはどの表示でも詳細な記録を保存します。
  除外条件は通常表示と全JSONモードで確認でき、要約・変更明細ではexclusionsに返します。
  複数IDは指定順に全件を照合し、全件validの場合だけ0、unknownがあれば2、それ以外は1です。
  複数IDのJSONはrunsに各結果、statusに全体の判定を持つオブジェクト1件です。
  例: checkstamp status <テストの実行ID> <静的検査の実行ID> --json-summary

判定の有効範囲:
  指定した入力と記録できた実行条件だけを確認します。
  未指定のファイル、環境変数や外部サービスの同一性は保証しません。
  実行中に変更されて元に戻った内容の検出も保証しません。

記録先:
  作業ディレクトリの .checkstamp/runs/<実行ID>.json
  list と status は読み取り専用です。run には記録の作成・置換の権限が必要です。
  保存先のエラーは issues の operation・cause・os_error（取得時）で確認できます。
  .git の管理領域と .checkstamp は入力の収集対象から除外します。
  Gitで管理する場合は、必要に応じて .gitignore に /.checkstamp/ を追加してください。
  checkstamp 自身が .gitignore を変更することはありません。

仕様は docs/requirements.md、実装順は docs/development-plan.md を参照してください。
`

// Run は案内、検証の実行、記録の照合・一覧を扱い終了コードを返す。自身は終了しない。
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return invalidArguments(stderr)
	}

	switch args[0] {
	case "--help", "-h":
		if len(args) != 1 {
			return invalidArguments(stderr)
		}
		return writeOutput(stdout, stderr, helpText)
	case "--version":
		if len(args) != 1 {
			return invalidArguments(stderr)
		}
		return writeOutput(stdout, stderr, "checkstamp "+version.String()+"\n")
	case "run":
		if subcommandHelp(args[1:]) {
			return writeOutput(stdout, stderr, runHelpText)
		}
		return runCommand(args[1:], stdout, stderr)
	case "status":
		if subcommandHelp(args[1:]) {
			return writeOutput(stdout, stderr, statusHelpText)
		}
		return runStatus(args[1:], stdout, stderr)
	case "list":
		if subcommandHelp(args[1:]) {
			return writeOutput(stdout, stderr, listHelpText)
		}
		return runList(args[1:], stdout, stderr)
	default:
		return invalidArguments(stderr)
	}
}

func subcommandHelp(args []string) bool {
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
}

func invalidArguments(stderr io.Writer) int {
	// 未知の引数には機密値が含まれ得るため、生の値を診断へ転記しない。
	fmt.Fprintln(stderr, "checkstamp: 引数が正しくありません。使い方は --help で確認してください。")
	return 64
}

func writeOutput(stdout, stderr io.Writer, value string) int {
	if _, err := io.WriteString(stdout, value); err != nil {
		fmt.Fprintln(stderr, "checkstamp: 標準出力へ書き込めませんでした。")
		return 125
	}
	return 0
}
