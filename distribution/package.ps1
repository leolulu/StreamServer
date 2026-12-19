# Run after building StreamServer-Web.exe. CI archives the contents of dist/.
$ErrorActionPreference = 'Stop'
$project = Split-Path -Parent $PSScriptRoot
$output = Join-Path $project 'dist'
$files = [ordered]@{
    'StreamServer-Web.exe' = 'StreamServer-Web.exe'
    'config.toml' = 'distribution/config.toml'
    'media/放视频到这里.txt' = 'distribution/放视频到这里.txt'
    'README.md' = 'README.md'
    'notices/组件说明.txt' = 'notices/组件说明.txt'
    'notices/TOML.txt' = 'notices/TOML.txt'
    'notices/x-sys.txt' = 'notices/x-sys.txt'
    'notices/Go.txt' = 'notices/Go.txt'
}
if (Test-Path -LiteralPath $output) {
    throw "Output directory already exists at $output. Move it aside before packaging."
}
foreach ($file in $files.Values) {
    if (-not (Test-Path -LiteralPath (Join-Path $project $file) -PathType Leaf)) {
        throw "Missing $file"
    }
}
foreach ($dir in @($output, (Join-Path $output 'media'), (Join-Path $output 'notices'))) {
    New-Item -ItemType Directory -Path $dir | Out-Null
}
foreach ($item in $files.GetEnumerator()) {
    Copy-Item -LiteralPath (Join-Path $project $item.Value) -Destination (Join-Path $output $item.Key)
}
