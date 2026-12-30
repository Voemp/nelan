# MyGo's executable already has the directory page. Its generated PowerShell
# downloader skips it with /S. Keep its architecture selection, download,
# checksum verification, cleanup and unattended path unchanged.
param([string]$Directory = 'build')

$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath $Directory).Path
$manifest = Join-Path $root 'SHA256SUMS'
$sums = [IO.File]::ReadAllText($manifest)
# A release has a single copy, a local build one per architecture.
$files = @(@('install.ps1', 'windows-amd64/install.ps1', 'windows-arm64/install.ps1') |
    ForEach-Object { Join-Path $root $_ } |
    Where-Object { Test-Path -LiteralPath $_ -PathType Leaf })
if (!$files) { throw 'Missing MyGo install.ps1' }
$scriptPath = $files[0]
$original = (Get-FileHash -LiteralPath $scriptPath -Algorithm SHA256).Hash.ToLowerInvariant()
$line = '(?m)^([0-9a-f]{64})  install\.ps1(?=\r?$)'
$entries = [regex]::Matches($sums, $line)
if ($entries.Count -ne 1 -or $entries[0].Groups[1].Value -ne $original) {
    throw 'Unexpected install.ps1 checksum'
}
foreach ($file in $files) {
    if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $original) {
        throw 'Different install.ps1 files for the Windows architectures'
    }
}

# Insert after verifying the download and before closing any running app.
# The wizard handles the chosen directory, shortcuts, and launching the app.
$script = [IO.File]::ReadAllText($scriptPath)
$wizard = @'
		if (-not $noOpen -and $env:NELAN_SILENT -ne '1' -and [Environment]::UserInteractive -and
			[Environment]::GetCommandLineArgs() -notcontains '-NonInteractive') {
			Write-Host "Choose an installation folder in the $appName setup wizard."
			$wizard = Start-Process -FilePath $setup -PassThru
			# -Wait would also wait for the app opened on the finish page.
			$wizard.WaitForExit()
			if ($wizard.ExitCode -eq 1) {
				Write-Host 'Installation cancelled.'
				return
			}
			if ($wizard.ExitCode -ne 0) { throw "Setup failed with exit code $($wizard.ExitCode)" }
			return
		}

'@
$wizard = $wizard.Replace("`r`n", "`n")
if ($script.Contains($wizard)) { return } # Re-running the publish job.
$marker = "`t`t# The installed version's folder,"
$at = $script.IndexOf($marker, [StringComparison]::Ordinal)
if ($at -lt 0 -or $script.LastIndexOf($marker, [StringComparison]::Ordinal) -ne $at -or
    !$script.Substring(0, $at).Contains('if ($actual -ne $sum.ToUpperInvariant())') -or
    $script.Contains('NELAN_SILENT')) {
    throw 'MyGo install.ps1 changed. Check the installer launch before publishing.'
}
$script = $script.Insert($at, $wizard + "`n").Replace('silently. Made by mygo build.', 'with a directory chooser. Set NELAN_SILENT=1 for unattended installation.')
$utf8 = [Text.UTF8Encoding]::new($false)
foreach ($file in $files) { [IO.File]::WriteAllText($file, $script, $utf8) }
$hash = (Get-FileHash -LiteralPath $scriptPath -Algorithm SHA256).Hash.ToLowerInvariant()
[IO.File]::WriteAllText($manifest, [regex]::Replace($sums, $line, "$hash  install.ps1"), $utf8)
