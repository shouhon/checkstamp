[CmdletBinding()]
param(
    [switch]$Summary,
    [ValidateSet('Local', 'Codex')]
    [string]$StorageTest
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
$projectRoot = Split-Path -Parent $PSScriptRoot

Push-Location -LiteralPath $projectRoot
try {
    if (-not $IsWindows) {
        throw '配布物はWindows上で作成してください。'
    }
    $target = @(& go env GOOS GOARCH)
    if ($LASTEXITCODE -ne 0 -or $target.Count -ne 2 -or $target[0] -cne 'windows' -or $target[1] -cne 'amd64') {
        throw '配布対象はWindows/amd64です。Goのビルド対象を確認してください。'
    }

    & (Join-Path $PSScriptRoot 'check.ps1') -Summary:$Summary
    $version = (Get-Content -LiteralPath 'internal/version/VERSION' -Raw).Trim()
    $releaseDir = Join-Path $projectRoot "dist/release/$version"
    New-Item -ItemType Directory -Path $releaseDir -Force | Out-Null

    $archiveName = "checkstamp_${version}_windows_amd64.zip"
    $archivePath = Join-Path $releaseDir $archiveName
    Compress-Archive -LiteralPath 'dist/checkstamp.exe', 'LICENSE' -DestinationPath $archivePath -Force
    $archiveHash = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()

    $manifest = [ordered]@{
        version = $version
        description = '検証コマンドの結果と、明示したファイルの状態を結び付けて保存するCLI'
        homepage = 'https://github.com/shouhon/checkstamp'
        license = 'MIT'
        architecture = [ordered]@{
            '64bit' = [ordered]@{
                url = "https://github.com/shouhon/checkstamp/releases/download/v$version/$archiveName"
                hash = $archiveHash
            }
        }
        bin = 'checkstamp.exe'
    }
    $manifestPath = Join-Path $releaseDir 'checkstamp.json'
    $manifest | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $manifestPath -Encoding utf8NoBOM
    $manifestHash = (Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $checksumsPath = Join-Path $releaseDir 'checksums.txt'
    @(
        "$archiveHash  $archiveName"
        "$manifestHash  checkstamp.json"
    ) | Set-Content -LiteralPath $checksumsPath -Encoding utf8NoBOM

    # 生成したZIP・Scoop定義・チェックサムの整合と展開後の実行ファイルを検証する。
    $savedManifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    if ($savedManifest.version -cne $version -or $savedManifest.architecture.'64bit'.hash -cne $archiveHash -or $savedManifest.bin -cne 'checkstamp.exe' -or $savedManifest.license -cne 'MIT') {
        throw 'Scoop定義の版・ハッシュ・実行ファイル名・ライセンスが一致しません。'
    }
    $savedChecksums = @(Get-Content -LiteralPath $checksumsPath)
    if ($savedChecksums.Count -ne 2 -or $savedChecksums[0] -cne "$archiveHash  $archiveName" -or $savedChecksums[1] -cne "$manifestHash  checkstamp.json") {
        throw 'checksums.txt の内容が生成ファイルと一致しません。'
    }
    $verifyDir = Join-Path ([IO.Path]::GetTempPath()) ("checkstamp-package-verify-" + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $verifyDir -Force | Out-Null
    try {
        Expand-Archive -LiteralPath $archivePath -DestinationPath $verifyDir -Force
        $unpackedExe = Join-Path $verifyDir 'checkstamp.exe'
        $unpackedLicense = Join-Path $verifyDir 'LICENSE'
        if (-not (Test-Path -LiteralPath $unpackedExe) -or -not (Test-Path -LiteralPath $unpackedLicense)) {
            throw '配布ZIPに checkstamp.exe または LICENSE が含まれていません。'
        }
        $builtExeHash = (Get-FileHash -LiteralPath 'dist/checkstamp.exe' -Algorithm SHA256).Hash.ToLowerInvariant()
        $unpackedExeHash = (Get-FileHash -LiteralPath $unpackedExe -Algorithm SHA256).Hash.ToLowerInvariant()
        $licenseHash = (Get-FileHash -LiteralPath 'LICENSE' -Algorithm SHA256).Hash.ToLowerInvariant()
        $unpackedLicenseHash = (Get-FileHash -LiteralPath $unpackedLicense -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($builtExeHash -cne $unpackedExeHash -or $licenseHash -cne $unpackedLicenseHash) {
            throw '配布ZIPを展開したファイルが元ファイルと一致しません。'
        }
        $unpackedVersion = (& $unpackedExe --version | Out-String).Trim()
        if ($LASTEXITCODE -ne 0 -or $unpackedVersion -cne "checkstamp $version") {
            throw "展開後の版表示が一致しません: '$unpackedVersion'（期待値: 'checkstamp $version'、終了コード: $LASTEXITCODE）。"
        }
        & $unpackedExe --help > $null
        if ($LASTEXITCODE -ne 0) {
            throw "展開後のヘルプ表示に失敗しました（終了コード: $LASTEXITCODE）。"
        }
        if ($StorageTest) {
            & (Join-Path $PSScriptRoot 'test-storage-access.ps1') -Executable $unpackedExe -CodexSandbox:($StorageTest -eq 'Codex')
        }
    }
    finally {
        Remove-Item -LiteralPath $verifyDir -Recurse -Force -ErrorAction SilentlyContinue
    }

    Write-Host "配布準備完了: dist/release/$version"
    if (-not $Summary) {
        Write-Host 'ZIP、checkstamp.json、checksums.txtを作成し、展開検証に成功しました。'
    }
}
finally {
    Pop-Location
}
