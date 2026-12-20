# Run after building StreamServer-Web.exe. CI archives the contents of dist/.
$ErrorActionPreference = 'Stop'
$project = Split-Path -Parent $PSScriptRoot
$output = Join-Path $project 'dist'
$files = [ordered]@{
    'StreamServer-Web.exe' = 'StreamServer-Web.exe'
    'config.toml' = 'distribution/config.toml'
    'media/放视频到这里.txt' = 'distribution/放视频到这里.txt'
}
$licenses = [ordered]@{
    'Go 运行时及标准库' = 'notices/Go.txt'
    'golang.org/x/sys' = 'notices/x-sys.txt'
    'github.com/BurntSushi/toml' = 'notices/TOML.txt'
}
if (Test-Path -LiteralPath $output) {
    throw "Output directory already exists at $output. Move it aside before packaging."
}
foreach ($file in $files.Values) {
    if (-not (Test-Path -LiteralPath (Join-Path $project $file) -PathType Leaf)) {
        throw "Missing $file"
    }
}

# Include each distinct license once in the packaged README.
$readme = Get-Content -LiteralPath (Join-Path $project 'README.md') -Raw -Encoding utf8
$readme += "`n## 第三方许可`n"
$notices = foreach ($item in $licenses.GetEnumerator()) {
    $text = Get-Content -LiteralPath (Join-Path $project $item.Value) -Raw -Encoding utf8
    if ([string]::IsNullOrWhiteSpace($text)) {
        throw "Empty license file: $($item.Value)"
    }
    [pscustomobject]@{ Component = $item.Key; License = $text.TrimEnd() }
}
foreach ($group in ($notices | Group-Object -Property License -CaseSensitive)) {
    $title = $group.Group.Component -join '、'
    $readme += @('', "### $title", '', '```text', $group.Group[0].License, '```', '') -join "`n"
}

New-Item -ItemType Directory -Path (Join-Path $output 'media') | Out-Null
foreach ($item in $files.GetEnumerator()) {
    Copy-Item -LiteralPath (Join-Path $project $item.Value) -Destination (Join-Path $output $item.Key)
}
Set-Content -LiteralPath (Join-Path $output 'README.md') -Value $readme -Encoding utf8NoBOM -NoNewline
