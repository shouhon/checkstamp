# checkstamp

検証コマンドの結果と、そのときのファイルの状態を結び付けて保存する、Windows向けのコマンドラインツールです。

テストや静的検査に使うコマンドと、その結果に影響するファイルやディレクトリを指定します。checkstampはファイルのSHA-256と実行結果を記録し、後から現在のファイルと照合できます。

## 利用場面と得られる結果

たとえば、Goプロジェクトでテストが通った後にコードを修正したとき、前回の結果をまだ使えるか確かめられます。テスト時に記録した入力と現在の状態を照合し、テストをやり直すか判断できます。

```mermaid
---
config:
  flowchart:
    wrappingWidth: 280
---
flowchart TD
    situation["Goのテストに通った後でコードを修正<br/>前回の結果はまだ有効？"]
    situation --> action["run でテスト結果と入力の状態を記録<br/>修正後、実行IDで status を実行"]
    action --> result["入力が変わっていれば stale と表示<br/>テストをやり直す判断ができる"]
```

```powershell
# このリポジトリのルートで、テストを実行して記録します。
checkstamp run --label unit --input cmd --input internal --input go.mod -- go test ./...

# 表示された実行IDで、現在のファイルと照合します。
$runId = 'ここを表示された実行IDに置き換える'
checkstamp status $runId
```

## 特徴

- 検証の前後と照合時のファイルを比較し、追加・削除・変更を検出します。
- `status` は検証コマンドを再実行せず、ファイルと記録を読み取ります。
- `list` でラベルから過去の実行IDを探し、各コマンドの `--help`・`-h` で使い方を確認できます。
- 子プロセスの終了コードを保ち、日本語の案内とJSON出力に対応します。
- Windowsの中断通知と子孫プロセスの終了を扱います。
- 引数の生値、環境変数の値、標準出力・標準エラー、入力ファイルの本文を記録へ保存しません。
- 単体の実行ファイルで動作し、checkstamp自体の実行にGoやGitは不要です。

## 動作環境

- Windows 11（x64）
- PowerShell 7
- 実行する検証コマンドと、その実行環境

## インストール

ソースコードは[GitHub](https://github.com/shouhon/checkstamp)、実行ファイルは[GitHub Releases](https://github.com/shouhon/checkstamp/releases)で配布します。

Scoopと手動導入には、配布ファイルを添付した公開Releaseが必要です。公開前は[ソースからビルド](#開発)してください。

### Scoop

[Scoop](https://scoop.sh/)を導入済みのPowerShellで実行します。Releaseに添付する定義ファイルのURLを指定するため、追加のバケット登録は不要です。[URLを指定する導入方法](https://github.com/ScoopInstaller/Scoop/wiki/Creating-an-app-manifest)はScoopの公式文書を参照してください。

```powershell
scoop install https://github.com/shouhon/checkstamp/releases/latest/download/checkstamp.json
checkstamp --version
```

更新とアンインストールは次のとおりです。

```powershell
scoop update checkstamp
scoop uninstall checkstamp
```

### 手動ダウンロード

1. [Releases](https://github.com/shouhon/checkstamp/releases)から `checkstamp_<版番号>_windows_amd64.zip` をダウンロードします。
2. ZIPを展開し、`checkstamp.exe` と `LICENSE` を同じディレクトリに置きます。
3. 配置先を `PATH` に追加するか、実行ファイルのパスを直接指定します。

```powershell
.\checkstamp.exe --version
.\checkstamp.exe --help
```

同じReleaseの `checksums.txt` と、`Get-FileHash -Algorithm SHA256 <ZIPのパス>` の結果で、ダウンロードしたZIPの整合性を確認できます。

## 使い方

`checkstamp run --help`、`checkstamp status --help`、`checkstamp list --help` で、それぞれの構文・オプション・使用例を表示します。`-h` も同じ意味です。ヘルプは単独で指定し、記録の読取・作成・更新やコマンドの実行は行いません。`run` の `--` 以降の `--help`・`-h` は子コマンドへ渡します。

### 検証を実行して記録する

検証したいプロジェクトのルートで、入力と実行するコマンドを明示します。次は、このリポジトリのソースを検証する例です。

```powershell
checkstamp run --label unit --input cmd --input internal --input go.mod -- go test ./...
```

`--label` は空でない名前、`--input` は1件以上の相対パス（`--inputs-from` または `--inputs-from-label` を使う場合は省略可）が必須です。ファイルまたはディレクトリを指定できます。`--` 以降を子のコマンドと引数として渡します。別のプロジェクトでは、その検証に必要な入力へ置き換えてください。

同じ入力・除外条件で複数の検証を実行する場合は、`--inputs-from <実行ID>` または `--inputs-from-label <ラベル>` で既存の完了済み記録から入力と除外の定義だけを引き継げます。`--inputs-from-label` は指定ラベル（大文字小文字を区別する完全一致）の最新完了記録を参照します。どちらも過去の判定・ハッシュ・コマンド・環境は流用せず、必ず現在の入力を再ハッシュして新しい記録を作成します。追加の `--input` や `--exclude` も併用できます（`--inputs-from` と `--inputs-from-label` の同時指定はできません）。

`--inputs-from-label` は、該当ラベルの最新記録が未完了の場合や、保存先にラベルを確認できない破損・未対応・読取不能・名前不正の記録がある場合に、古い記録へ黙ってフォールバックせず起動前に終了コード125で停止します。

```powershell
# 最初の検証記録から入力・除外条件を引き継いで別の検査を実行します。
checkstamp run --label vet --inputs-from $runId -- go vet ./...

# 指定ラベルの最新完了記録から入力・除外条件を引き継いで再実行します。
checkstamp run --label unit --inputs-from-label unit --quiet-on-pass --json-summary -- go test ./...
```

テスト成功時の冗長な出力を抑えたい場合は、`--quiet-on-pass` または `--tail-on-fail <行数>`（1～1000行、既定80行）を指定します。子コマンドが終了コード0で通常終了したときは子の出力を抑え、失敗・中断時だけ末尾（上限256KiB）を標準エラーへ表示します。省略が発生した場合は固定の通知を標準エラーへ添えます。

```powershell
$result = checkstamp run --label unit --inputs-from $runId --quiet-on-pass --tail-on-fail 50 --json-summary -- go test ./... | ConvertFrom-Json
```

入力の収集に失敗すると、例えば「2番目の --input の対象が存在しません。子プロセスは起動していません。」と表示します。番号は正規化や重複除去の前の指定順（1始まり）です。不存在・読取不能・未対応入力などを区別し、標準エラーと全JSONモードの `issues` に同じ説明を返します。この診断に入力名やOSエラーの全文は含めず、番号や詳細な原因を特定できない場合は推測しません。最初に検出した1件で停止します。

通常は子プロセスの標準出力と標準エラーを元の出力先へ流し、実行IDと判定を標準エラーへ表示します。記録は、実行時の作業ディレクトリの `.checkstamp/runs/<実行ID>.json` に保存します。同じラベルでも過去の記録を上書きしません。

実行ファイル（`.exe` / `.com`）を直接起動します。PowerShellスクリプトを実行する場合は、`-- pwsh -NoProfile -File .\scripts\test.ps1` のようにPowerShellを明示します。

### 生成物を明示的に除外する

ディレクトリを入力にしたまま、生成されるキャッシュなどを `--exclude` で除外できます。

```powershell
$result = checkstamp run --label python-tests --input src --exclude '**/__pycache__/**' --json-summary -- python.exe -m unittest | ConvertFrom-Json
```

除外パターンは作業ディレクトリを基準に `/` 区切りで指定し、複数回指定できます。`*`・`?`・文字クラス（`[ab]` など）は1階層内、構成要素全体の `**` は0階層以上に一致します。大文字小文字は区別しません。`**/__pycache__/**` は `__pycache__` ディレクトリ自体とその配下に一致します。一致したディレクトリは探索しません。

除外条件は記録へ保存し、`status` でも同じ条件を使います。キャッシュだけの追加・更新では入力変更とならず、除外されていないソースの変更・追加・削除は引き続き検出します。既定では管理領域以外を除外せず、Gitの設定も参照しません。明示した `--input` 自身やその祖先を除外する指定は引数エラーになります。探索する項目のリンク・再解析ポイントは、除外に一致しても拒否します。

通常表示では除外条件を表示し、詳細JSONと保存記録では各一覧の `exclude_patterns` と、実際に除外した範囲の `excluded` を確認できます。要約・変更明細のJSONには、明示除外がある場合だけ `exclusions: {"base":"working_directory","patterns":[...]}` を加えます。

### ラベルから実行IDを探す

記録を作った作業ディレクトリで、保存済みの履歴を読み取ります。

```powershell
checkstamp list --label unit --limit 10
$history = checkstamp list --label unit --limit 10 --json-summary | ConvertFrom-Json
# runs から選んだ実行IDを指定し、現在の有効性を必ず確認します。
$runId = '一覧から選んだ実行ID'
checkstamp status $runId --json-summary
```

一覧には実行ID、ラベル、開始・終了のUTC日時、所要時間（`duration_ms`）、保存時の判定、子の終了コードと問題を返し、入力一覧やハッシュは出しません。`--label` は大文字小文字を区別する完全一致で、省略すると全ラベルです。`--limit` は1～1000件、既定は20件です。開始日時の新しい順、同時刻は実行IDの昇順に並べます。日時を読み取れない記録は先に表示し、ラベル不明の記録も表示します。

一覧は現在の入力を読み取らず、子コマンドを再実行せず、記録や入力を書き換えません。`recorded_status` は保存時の判定です。最新の記録や保存時の `valid` だけで現在も有効だと判断せず、選んだ実行IDを `status` で照合してください。

JSONはオブジェクト1件で、`status` は一覧の読取結果です。`complete` は読取完了（終了コード0）、`partial` は未完了・破損・未対応形式・読取不能や名前が不正な記録あり（2）、`unknown` は保存先・一覧自体の読取不能（2）、`invalid_arguments` は引数エラー（64）です。失敗した検証でも記録を正常に読めれば `complete` になります。記録先が未作成、または条件に一致する記録がなければ `runs: []`、一覧自体の読取不能は `runs: null` です。

`has_more` は表示対象が件数制限の外にも残るか、`unavailable_count` は読取不成立件数を示します。未完了などの問題を見落とさないよう、この件数にはラベルの絞り込み・表示制限の外も含みます。未取得のラベル・日時・保存時判定・終了コードなどは `null` とし、問題の種類は `issues` で区別します。

### 現在の入力と照合する

記録を作成した作業ディレクトリで、表示された実行IDを指定します。

```powershell
$runId = 'ここを表示された実行IDに置き換える'
checkstamp status $runId
```

選んだ複数の実行IDをまとめて照合できます。例えばテスト・静的検査・型検査の結果を採用する前に、同じ作業ディレクトリで実行します。

```powershell
$runIds = @('テストの実行ID', '静的検査の実行ID', '型検査の実行ID')
$json = checkstamp status @runIds --json-summary
$statusExit = $LASTEXITCODE
$result = $json | ConvertFrom-Json
$result.status # 全体の判定
$result.runs   # 各IDの判定・子の終了コード・変更件数・問題
```

全件 `valid` の場合だけ終了コード0、1件でも `unknown` なら2、それ以外は1です。全体の判定も、下表の優先順位を使います。読めない記録があっても他のIDを照合し、最後の結果だけで成功を判断しません。外側のスクリプトへ終了コードを返す場合は、保持した `$statusExit` を使います。

複数IDのJSONは `schema_version`・`command`・`status`（全体）・`runs`（各結果）を持つオブジェクト1件です。`--json`・`--json-summary`・`--json-changes` の各モードで、`runs` の各要素は単一IDの結果と同じ形式になります。単一IDの出力は従来どおりです。

指定順と重複を保ち、各IDの入力・除外条件を使います。全IDを事前に検査し、不正な引数があれば照合せず64を返します。その場合のJSONは従来の `invalid_arguments` の形式です。各IDを順次読み取るため、全件の入力を同じ瞬間の状態に固定するものではありません。

| 判定 | 意味 | `status` の終了コード |
| --- | --- | --- |
| `valid` | 検証に成功し、実行前後と現在の入力が一致している | 0 |
| `stale` | 記録後に入力が変わった | 1 |
| `failed` | 検証コマンドが0以外で終了した | 1 |
| `unstable` | 検証の実行前後で入力が変わった | 1 |
| `interrupted` | 中断を記録した | 1 |
| `unknown` | 記録が未完了・破損・未対応、または入力などを読み取れない | 2 |

複数の状態が重なる場合は、`unknown` → `interrupted` → `failed` → `unstable` → `stale` → `valid` の順で判定します。引数の誤りは64です。

`run` は起動後の子プロセスの終了コードをそのまま返します。起動前の入力読取・記録保存の失敗や起動不能は125、引数の誤りは64です。起動後の記録失敗でも子の終了コードを変えないため、記録が成立したかは `status` で確認してください。

### JSONで受け取る

入力が多い場合は `--json-summary` を使うと、入力一覧や差分の明細を含めない短いJSONオブジェクトを1件受け取れます。`run` の子プロセスの標準出力・標準エラーは、どちらも標準エラーへ流します。

```powershell
$result = checkstamp run --label unit --input cmd --input internal --input go.mod --json-summary -- go test ./... | ConvertFrom-Json
checkstamp status $result.run_id --json-summary
```

照合時の要約は次の形式です。

```json
{"schema_version":2,"command":"status","run_id":"0123456789abcdef0123456789abcdef","status":"valid","child_exit_code":0,"duration_ms":125,"change_count":0,"current_change_count":0,"issues":[]}
```

`duration_ms` は開始日時と終了日時から算出したミリ秒単位の実行所要時間（未完了・起動前失敗・破損・時刻逆転時は `null`）、`change_count` は実行前後、`current_change_count` は最後の記録から現在までの変更件数です。変更されたパスをファイル・ディレクトリとも各1件として数え、未確認の件数と取得できない終了コードは `null` です。`run` は現在との再照合を行わないため、`current_change_count` は常に `null` です。問題は `issues` の識別子と日本語の説明で確認できます。

実行前後の詳しい入力一覧と差分は、どの表示でも `.checkstamp/runs/<実行ID>.json` に保存します。現在の入力一覧も必要な場合は `checkstamp status $result.run_id --json` を使ってください。

変更されたパスだけを調べる場合は `--json-changes` を使います。

```powershell
$changes = checkstamp status $result.run_id --json-changes | ConvertFrom-Json
$changes.changes          # 検証の実行前後の差分
$changes.current_changes  # 最後の記録から現在までの差分
```

要約の項目に `changes` と `current_changes` を加え、変更パス・変更種類（`added` / `removed` / `modified`）と、存在する側の種類・SHA-256を返します。確認済みで変更がなければ `[]`、読み取れないなどで未確認なら `null` です。`run --json-changes` も使えますが、現在との再照合を行わないため `current_changes` は常に `null` です。変更のない入力一覧は含めず、検証コマンドも再実行しません。

どのJSONモードも標準出力はJSONオブジェクト1件で、`run` の子の両出力は標準エラーへ流します。`--json`・`--json-summary`・`--json-changes` の重複・併用は引数エラーです。

### 保存先へのアクセスが拒否されたとき

既存の結果を確認するだけなら、実行IDが分かる場合は `status`、探す場合は `list` を使います。どちらも記録を書き換えず、保存先の拡張属性やアクセス制御リストの読み取りも要求しません。`status` には現在の入力を読み取る権限も必要です。`run` は新しい記録を作成・置換するため、読み取り専用の場所では実行できません。

保存先でエラーが起きたら、通常表示またはJSONの `issues` を確認してください。個々の記録の問題は、一覧や複数IDの照合では `runs[].issues` に入ります。例えば `operation: read_owner`、`cause: access_denied`、`os_error: 5` は、専用の保存先かどうかを示す `owner` ファイルの読み取りが拒否されたことを表します。

| `cause` | 次に確認すること |
| --- | --- |
| `access_denied` | 同じ操作を繰り返したり、自動で権限を上げたりせず、`operation` に示された操作が許可されているか確認します。 |
| `sharing_violation` | ほかのプロセスがファイルを占有しています。使用が終わってから読み取りを再試行します。 |
| `not_found` | 記録を作った作業ディレクトリか、必要なファイルがあるかを確認します。 |
| `owner_mismatch`・`identity_mismatch`・`unsupported_type` | 所有情報の不一致、保存先の差し替え、リンクなどを確認します。既存の保存先を削除・初期化しないでください。 |
| `io_error` | 原因を絞り込めません。操作と、取得できた場合はOSエラー番号を確認します。 |

`run` の開始記録に失敗すると、子コマンドを起動せず125で終了します。完了記録の失敗時には子コマンドがすでに実行されており、子の終了コードを保ちます。再実行の前に `status` と `issues` を確認してください。

### 中断と記録の管理

Ctrl+C / Ctrl+Breakで子のプロセス群へ中断を通知し、2秒後または再度の中断でジョブ全体を終了します。通常終了でも残った子孫を終了し、その終了を確認してから入力を再収集します。checkstampが強制終了された場合は、開始記録を `unknown` として残します。方式と制約は[実行と中断](docs/input-and-record.md#実行と中断)を参照してください。

Gitで管理するプロジェクトでは、必要に応じて `.gitignore` に `/.checkstamp/` を追加してください。checkstamp自身が `.gitignore` やプロジェクト設定を変更することはありません。

## 制約

- 判定は、指定した入力と記録できた実行条件に限ります。未指定のファイル、環境変数、外部サービスの変化は確認しません。
- 依存入力の自動推定、結果を使った実行省略、自動再検証は行いません。
- 実行中に変更され、元に戻った内容の検出は保証しません。
- 入力内のシンボリックリンクや特殊ファイルは未対応です。作業ディレクトリの範囲外も指定できません。
- `.git` の管理領域と `.checkstamp` は入力の収集対象から除外します。

詳しい条件は[要件定義書](docs/requirements.md)と[入力・記録の仕様](docs/input-and-record.md)を参照してください。

## 開発

Windows 11・PowerShell 7・Go 1.27.0以上・Gitを使用します。確認済みのGo版は1.27.3です。外部のGoモジュールは使用していません。

```powershell
git clone https://github.com/shouhon/checkstamp.git
cd checkstamp
pwsh -NoProfile -File .\scripts\check.ps1
.\dist\checkstamp.exe --help
```

`check.ps1` はモジュール整合性、整形、静的検査、テスト、自動リリースの判定・失敗処理、ビルド、版表示、ヘルプ表示を確認し、失敗時に停止します。自動リリースの試験は一時的なGitリポジトリとGitHub CLIの代替関数を使い、外部へ書き込みません。ソースを自動で整形し直すことはありません。

検査の経過表示を省くには `-Summary` を付けます。検査項目は同じで、未整形ファイル名やテストの失敗は表示します。配布準備をする場合は `package.ps1` が必須検査も実行するため、同じ版・同じ変更内容で次の両方を実行する必要はありません。

| 目的 | 実行するコマンド |
| --- | --- |
| 通常の必須検査 | `pwsh -NoProfile -File .\scripts\check.ps1 -Summary` |
| 必須検査と配布物の作成・展開検証 | `pwsh -NoProfile -File .\scripts\package.ps1 -Summary` |
| ビルド済みの実行ファイルで[保存先の権限を確認](docs/releasing.md#保存先の権限を確認する) | `pwsh -NoProfile -File .\scripts\test-storage-access.ps1` |

ビルドだけなら次を実行します。

```powershell
pwsh -NoProfile -File .\scripts\build.ps1
```

成果物は `dist/checkstamp.exe` です。Goファイルの整形には `gofmt -w ./cmd ./internal` を使用します。終了コードの確認には、`go run` ではなくビルドした実行ファイルを使用してください。

版番号の正本は `internal/version/VERSION`、新しい保存・JSON形式は `schema_version: 2` です。形式1の既存記録も、明示除外なしとして読み取れます。形式2の記録には0.6.0以降のCLIを使ってください。配布物の作成方法は[リリース手順](docs/releasing.md)、実装と受入確認は[開発計画](docs/development-plan.md)、変更時の規則は[AGENTS.md](AGENTS.md)にまとめています。

GitHub Actionsは `main` へのpushと `main` 宛てのプルリクエストで検査・配布準備を実行します。`main` へのpushで版番号の値が変わった場合は、検査成功後にタグとGitHub Releaseを作成し、ZIP・Scoop定義・ハッシュ一覧を公開します。公開済みの同じ版は上書きしません。失敗時の再実行は[自動公開の手順](docs/releasing.md#mainへのpushで自動公開する)を参照してください。

## 不具合報告・改善提案

[GitHub Issues](https://github.com/shouhon/checkstamp/issues)で受け付けます。`checkstamp --version`、Windows・PowerShellの版、再現手順、期待した結果と実際の結果を添えてください。引数、出力、記録に含まれる機密情報は除いてください。

## ライセンス

[MIT License](LICENSE)
