#requires -Version 7.3
# Build two throwaway test-only packages. This script never starts adb.
param([string]$BuildTools = "36.0.0")
$ErrorActionPreference = "Stop"
$PSNativeCommandUseErrorActionPreference = $true
if (!$env:ANDROID_HOME -or !$env:JAVA_HOME) {
    throw "Set ANDROID_HOME and JAVA_HOME first."
}
$tools = Join-Path $env:ANDROID_HOME "build-tools\$BuildTools"
$sdk = Join-Path $env:ANDROID_HOME "platforms\android-36\android.jar"
$jdk = Join-Path $env:JAVA_HOME "bin"
$stage = [IO.Directory]::CreateTempSubdirectory("nelan-scope-").FullName
$key = Join-Path $stage "test-only.p12"
Push-Location -LiteralPath $stage
try {
    & "$jdk\javac.exe" --release 11 -cp $sdk -d . (Join-Path $PSScriptRoot "Probe.java")
    & "$tools\d8.bat" --min-api 26 --lib $sdk --output . "nelan/fixture/Probe.class"
    & "$jdk\keytool.exe" -genkeypair -keystore $key -storetype PKCS12 -storepass android -keypass android -alias fixture -keyalg RSA -keysize 2048 -validity 2 -dname "CN=Offline UID Test"
    foreach ($name in @("one", "two")) {
        @"
<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="nelan.fixture.$name">
    <uses-sdk android:minSdkVersion="26" android:targetSdkVersion="36" />
    <uses-permission android:name="android.permission.INTERNET" />
    <uses-permission android:name="android.permission.ACCESS_NETWORK_STATE" />
    <application android:testOnly="true" android:allowBackup="false" android:label="Local test $name">
        <activity android:name="nelan.fixture.Probe" android:exported="true">
            <intent-filter>
                <action android:name="android.intent.action.MAIN" />
                <category android:name="android.intent.category.LAUNCHER" />
            </intent-filter>
        </activity>
    </application>
</manifest>
"@ | Set-Content -LiteralPath "AndroidManifest.xml" -Encoding utf8NoBOM
        & "$tools\aapt2.exe" link -I $sdk -o "$name-unsigned.apk" --manifest AndroidManifest.xml
        & "$jdk\jar.exe" uf "$name-unsigned.apk" classes.dex
        & "$tools\zipalign.exe" -f 4 "$name-unsigned.apk" "$name-aligned.apk"
        & "$tools\apksigner.bat" sign --ks $key --ks-pass pass:android --out "$name.apk" "$name-aligned.apk"
        & "$tools\apksigner.bat" verify "$name.apk"
        Write-Output (Join-Path $stage "$name.apk")
    }
} finally {
    if (Test-Path -LiteralPath $key -PathType Leaf) {
        Remove-Item -LiteralPath $key
    }
    Pop-Location
}
