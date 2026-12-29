# Run from a full checkout of the push. Output only the commits introduced on main.
param(
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-f]{40}$')][string]$Before,
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-f]{40}$')][string]$Head
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$prefix = 'v1.0'
$patch = -1
$history = $Head
$pushed = $Head
if ($Before -ne ('0' * 40)) {
    git merge-base --is-ancestor $Before $Head
    $pushed = "$Before..$Head"

    # Only tags preceding this push can be a base, even when re-running a published build.
    $tags = git tag --merged $Before --sort=-version:refname --list 'v*'
    foreach ($tag in $tags) {
        if ($tag -cmatch '^(v[0-9]+\.[0-9]+)\.([0-9]+)$') {
            $prefix = $Matches[1]
            $patch = [long]$Matches[2]
            $history = "$tag..$Head"
            break
        }
    }
}

# Count main commits even if an earlier build is pending or failed. A retry keeps its number.
$commits = @(git rev-list --first-parent $pushed)
foreach ($sha in (git rev-list --first-parent --reverse $history)) {
    # Do not backfill builds from before automatic releases and embedded versions existed.
    if (!(git ls-tree --name-only $sha -- distribution/release-plan.ps1)) { continue }
    $patch++
    if ($sha -in $commits) {
        [pscustomobject]@{ commit = $sha; version = "$prefix.$patch" }
    }
}
