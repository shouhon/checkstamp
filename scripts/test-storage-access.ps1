[CmdletBinding()]
param(
    [string]$Executable = (Join-Path $PSScriptRoot '../dist/checkstamp.exe'),
    [switch]$CodexSandbox
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
if (-not $IsWindows) { throw '保存先の権限試験にはWindowsが必要です。' }
$binary = (Resolve-Path -LiteralPath $Executable).Path
if ($CodexSandbox) { $null = Get-Command codex -ErrorAction Stop }
$timer = [Diagnostics.Stopwatch]::StartNew()

# 作成と権限の設定・復元は同じ利用者が行う。制限付き環境には読み取りだけを渡す。
function Invoke-StorageCase([string[]]$Arguments, [int]$ExitCode, [string]$Status, [string]$Operation = '') {
    if ($CodexSandbox -and $Arguments[0] -in 'list', 'status') {
        $output = & codex sandbox -P ':read-only' -C $trial -- $binary @Arguments 2>&1
    } else {
        $output = & $binary @Arguments 2>&1
    }
    $actual = $LASTEXITCODE
    $case = "$($Arguments[0]) $Status $Operation".Trim()
    if ($actual -ne $ExitCode) {
        throw "$case の終了コードは $actual です（期待値 $ExitCode）。"
    }
    $stdout = @($output | Where-Object { $_ -is [string] })
    if ($stdout.Count -ne 1) { throw "$case のJSONを1件取得できませんでした。" }
    $result = $stdout[0] | ConvertFrom-Json
    if ($result.command -cne $Arguments[0] -or $result.status -cne $Status) {
        throw "$case の判定が一致しません。"
    }
    if ($Operation) {
        $issue = if ($Status -eq 'partial') { $result.runs[0].issues[0] } else { $result.issues[0] }
        if ($issue.operation -cne $Operation -or $issue.cause -cne 'access_denied' -or $issue.os_error -ne 5) {
            throw "$case の権限拒否の診断が一致しません。"
        }
    }
    # 子が起動した場合だけ標準エラーに現れる --version の出力でも確認する。
    if ($Arguments[0] -eq 'run' -and [bool]($output -match '^checkstamp \d+\.\d+\.\d+$') -ne ($ExitCode -eq 0)) {
        throw "$case で子コマンドの起動状態が一致しません。"
    }
    return $result
}

function Invoke-WithDeniedAccess([string]$Path, [System.Security.AccessControl.FileSystemRights]$Rights, [scriptblock]$Check) {
    if ($Path -notin @($storage, $owner, $runs, $record)) { throw '試験対象外のパスです。' }
    $original = Get-Acl -LiteralPath $Path
    $limited = Get-Acl -LiteralPath $Path
    # サンドボックスの利用者にも適用する。継承はせず、指定した項目だけを制限する。
    $everyone = [Security.Principal.SecurityIdentifier]::new('S-1-1-0')
    $limited.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($everyone, $Rights, 'Deny'))
    try {
        Set-Acl -LiteralPath $Path -AclObject $limited
        & $Check
    } finally {
        Set-Acl -LiteralPath $Path -AclObject $original
    }
}

function Get-StorageSnapshot {
    Get-ChildItem -LiteralPath $trial -Force -Recurse | Sort-Object FullName | ForEach-Object {
        $hash = if (-not $_.PSIsContainer) { (Get-FileHash -LiteralPath $_.FullName).Hash }
        "$($_.FullName) $($_.LastWriteTimeUtc.Ticks) $hash"
    }
}

$cache = Join-Path (Split-Path -Parent $PSScriptRoot) '.cache'
if (-not (Test-Path -LiteralPath $cache)) { $null = New-Item -ItemType Directory -Path $cache }
if ((Get-Item -LiteralPath $cache -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
    throw 'リンク先に試験データを作成できません。'
}
$trial = Join-Path $cache ('storage-test-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $trial
try {
    Push-Location -LiteralPath $trial
    try {
        Set-Content -LiteralPath 'sample.txt' -Value 'sample'
        $create = @('run', '--label', 'sample', '--input', 'sample.txt', '--json-summary', '--', $binary, '--version')
        $saved = Invoke-StorageCase $create 0 'valid'
        $id = $saved.run_id
        if ($id -cnotmatch '^[0-9a-f]{32}$') { throw '試験記録の実行IDが不正です。' }
        $storage = Join-Path $trial '.checkstamp'
        $owner = Join-Path $storage 'owner'
        $runs = Join-Path $storage 'runs'
        $record = Join-Path $runs "$id.json"
        $list = @('list', '--limit', '1', '--json-summary')
        $status = @('status', $id, '--json-summary')
        $before = Get-StorageSnapshot
        Invoke-WithDeniedAccess $storage ReadExtendedAttributes {
            Invoke-WithDeniedAccess $owner ReadExtendedAttributes {
                Invoke-WithDeniedAccess $runs 'ReadExtendedAttributes,CreateFiles' {
                    Invoke-WithDeniedAccess $record ReadExtendedAttributes {
                        $found = Invoke-StorageCase $list 0 'complete'
                        $valid = Invoke-StorageCase $status 0 'valid'
                        if ($found.runs.Count -ne 1 -or $found.runs[0].run_id -cne $id -or $valid.run_id -cne $id) {
                            throw '作成した記録と取得した記録が一致しません。'
                        }
                    }
                }
            }
        }
        Invoke-WithDeniedAccess $owner ReadData {
            $unknown = Invoke-StorageCase $list 2 'unknown' 'read_owner'
            if ($null -ne $unknown.runs -or $null -ne $unknown.unavailable_count) { throw '読取拒否を空の一覧として扱っています。' }
            $null = Invoke-StorageCase $status 2 'unknown' 'read_owner'
        }
        Invoke-WithDeniedAccess $runs ListDirectory {
            $null = Invoke-StorageCase $list 2 'unknown' 'open_runs'
        }
        Invoke-WithDeniedAccess $record ReadData {
            $partial = Invoke-StorageCase $list 2 'partial' 'read_record'
            if ($partial.unavailable_count -ne 1) { throw '読取不能の件数が一致しません。' }
            $null = Invoke-StorageCase $status 2 'unknown' 'read_record'
        }
        Invoke-WithDeniedAccess $runs CreateFiles {
            $failed = Invoke-StorageCase $create 125 'unknown' 'create_record'
            if ($null -ne $failed.child_exit_code -or $failed.issues[0].code -cne 'record_start_failed') {
                throw '記録作成拒否時の起動前停止を確認できません。'
            }
        }
        if (Compare-Object $before (Get-StorageSnapshot)) { throw '記録または入力の構成・更新日時・内容が変わりました。' }
    } finally {
        Pop-Location
    }
} finally {
    if ((Resolve-Path -LiteralPath $trial).Path -cne $trial -or (Split-Path -Parent $trial) -cne $cache -or
        (Get-Item -LiteralPath $cache, $trial -Force | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint })) {
        throw '試験フォルダーの位置が変わりました。'
    }
    Remove-Item -LiteralPath $trial -Recurse -Force
}
Write-Host ('保存先の権限試験に成功しました（{0:F1}秒）。' -f $timer.Elapsed.TotalSeconds)
