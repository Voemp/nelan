# Exercise the packaged script in a fresh PowerShell process with local
# artifacts. No network, registry lookups, process termination or installs.
param([string]$Directory = 'build')
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath $Directory).Path
$checksums = Join-Path $root 'SHA256SUMS'
$env:LOCALAPPDATA = $root
$env:NELAN_DOWNLOAD_URL = 'https://example.invalid/'
$env:PROCESSOR_ARCHITEW6432 = ''

function Test-Launch([string]$CPU, [int]$Code = 0, [switch]$Silent, [switch]$Corrupt) {
    $env:PROCESSOR_ARCHITECTURE = $CPU
    $env:NELAN_SILENT = [string][int]$Silent.IsPresent
    $env:NELAN_NO_OPEN = ''
    $packageDir = Join-Path $root "windows-$CPU"
    $bootstrap = Join-Path $packageDir 'install.ps1'
    $hash = (Get-FileHash -LiteralPath $bootstrap).Hash.ToLowerInvariant()
    if ("$hash  install.ps1" -cnotin [IO.File]::ReadAllLines($checksums)) { throw 'Missing script digest' }

    $previous = Join-Path $root 'previous installation'
    $trace = @{ Calls = @(); CheckedProcesses = $false; Waited = $false }
    function Invoke-WebRequest($Uri, $OutFile, [switch]$UseBasicParsing) {
        $name = ([uri]$Uri).Segments[-1]
        if ($name -eq 'SHA256SUMS') { Copy-Item -LiteralPath $checksums -Destination $OutFile }
        elseif ($name -like "nelan-setup-*-$CPU.exe") {
            Copy-Item -LiteralPath (Join-Path $packageDir $name) -Destination $OutFile
            if ($Corrupt) { [IO.File]::AppendAllText($OutFile, 'corrupt') }
        } else { throw "Unexpected download $Uri" }
    }
    function Get-CimInstance($ClassName) {
        if ($ClassName -eq 'Win32_Process') { $trace.CheckedProcesses = $true }
    }
    function Get-ItemProperty { @{ InstallLocation = $previous } }
    function Test-Path($LiteralPath) { $LiteralPath -eq (Join-Path $previous 'nelan.exe') }
    function Start-Process($FilePath, $ArgumentList, [switch]$Wait, [switch]$PassThru) {
        $trace.Calls += [IO.Path]::GetFileName($FilePath)
        if ($PassThru) {
            $trace.Setup = $FilePath
            $trace.Arguments = $ArgumentList
            $process = [pscustomobject]@{ ExitCode = $Code }
            $process | Add-Member ScriptMethod WaitForExit { $trace.Waited = $true }
            return $process
        }
    }
    $log = & $bootstrap 6>&1 | Out-String
    if ($Corrupt) {
        if ($trace.Calls.Count -or $log -notmatch 'SHA-256') { throw "Checksum rejection failed. $log" }
        return
    }
    if ($trace.Calls[0] -notlike "nelan-setup-*-$CPU.exe" -or [IO.File]::Exists($trace.Setup)) {
        throw "Missing installer launch or failed cleanup. $log"
    }
    if ($Silent) {
        if ($trace.Calls.Count -ne 2 -or $trace.Calls[1] -ne 'nelan.exe' -or
            $trace.Arguments -ne "/S /D=$previous") { throw "Lost silent installation path. $log" }
    } elseif ($trace.Calls.Count -ne 1 -or $trace.Arguments -or !$trace.Waited -or $trace.CheckedProcesses -or
        ($Code -eq 1 -and $log -notmatch 'cancelled') -or ($Code -eq 2 -and $log -notmatch 'exit code 2')) {
        throw "Unexpected wizard launch or status. $log"
    }
}

Test-Launch amd64
Test-Launch arm64
Test-Launch amd64 -Code 1
Test-Launch amd64 -Code 2
Test-Launch arm64 -Silent
Test-Launch amd64 -Corrupt
Write-Output 'Verified folder selection, cancellation, setup error, silent upgrade and download checks.'
