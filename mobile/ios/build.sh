#!/bin/bash
# Build locally. No installation, credential import or publishing.
set -euo pipefail
cd "$(dirname "$0")/../.."
root=$(pwd -P)
target=ios
platform=ios
sdk=iphoneos
arch=arm64
native_arch=arm64
extension_only=false

fail() { printf '%s\n' "$*" >&2; exit 1; }
value() {
    local result
    result=$(plutil -extract "$1" raw -o - "$2" 2>/dev/null) || return 1
    printf '%s' "$result"
}
config() { value "$1" mygo.json; }

for option in "$@"; do
    case "$option" in
        --simulator)
            target=iossimulator
            platform=ios/simulator
            sdk=iphonesimulator
            if [[ $(uname -m) != arm64 && $(sysctl -n hw.optional.arm64 2>/dev/null || true) != 1 ]]; then
                arch=amd64
                native_arch=x86_64
            fi
            ;;
        --extension-only) extension_only=true ;;
        *) fail "Usage: mobile/ios/build.sh [--simulator] [--extension-only]" ;;
    esac
done

[[ $(uname -s) == Darwin ]] || fail "The iOS build requires macOS and Xcode."
host=$(config ios.identifier || config identifier)
version=$(config version)
build_number=$(config ios.buildNumber || printf '%s' "$version")
minimum=$(config ios.minimumSystemVersion || printf '17.0')
distribution=$(config ios.distribution || printf 'app-store')
out=$(config out || printf 'dist')
extension=build/PacketTunnel.appex

i=0
while path=$(config "ios.extensions.$i.path"); do
    [[ $path != "$extension" ]] || break
    i=$((i + 1))
done
[[ $path == "$extension" ]] || fail "Add $extension to ios.extensions in mygo.json."
[[ -f mobile/core/include/nelan.h ]] || fail "Missing mobile/core/include/nelan.h"
if [[ $extension_only == false ]]; then
    GOOS=ios GOARCH="$arch" CGO_ENABLED=1 go list -mod=readonly -deps . |
        grep -Fx 'nelan/internal/mobile/iosvpn' >/dev/null ||
        fail "The iOS host must import nelan/internal/mobile/iosvpn."
fi

mkdir -p build
work=$(mktemp -d "$root/build/.packet-tunnel.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
(
    cd mobile/core
    go run ./cmd/build -target "$target" -arch "$arch"
)
core="$root/mobile/core/build/$target/$arch"
xcrun lipo "$core/libnelan.a" -verify_arch "$native_arch"

# MyGo signs both bundles after embedding, using distinct provisioning profiles.
xcodebuild -project mobile/ios/PacketTunnel.xcodeproj -target PacketTunnel \
    -configuration Release -sdk "$sdk" "ARCHS=$native_arch" \
    "NELAN_HOST_ID=$host" "NELAN_CORE_DIR=$core" \
    "MARKETING_VERSION=$version" "CURRENT_PROJECT_VERSION=$build_number" \
    "IPHONEOS_DEPLOYMENT_TARGET=$minimum" CODE_SIGNING_ALLOWED=NO \
    "OBJROOT=$work/obj" "SYMROOT=$work/products" "CONFIGURATION_BUILD_DIR=$work/app" build

check_extension() {
    local info="$1/Info.plist"
    [[ -x "$1/PacketTunnel" && -f "$1/PrivacyInfo.xcprivacy" && -s "$1/mihomo.LICENSE" ]] ||
        fail "Incomplete tunnel bundle"
    [[ $(value CFBundleIdentifier "$info") == "$host.PacketTunnel" &&
       $(value CFBundleShortVersionString "$info") == "$version" &&
       $(value CFBundleVersion "$info") == "$build_number" &&
       $(value NSExtension.NSExtensionPointIdentifier "$info") == com.apple.networkextension.packet-tunnel &&
       $(value NSExtension.NSExtensionPrincipalClass "$info") == PacketTunnel.PacketTunnelProvider ]] ||
        fail "Unexpected tunnel bundle metadata"
    xcrun lipo "$1/PacketTunnel" -verify_arch "$native_arch"
}

staged="$work/app/PacketTunnel.appex"
cp "$core/mihomo.LICENSE" "$staged/"
check_extension "$staged"
if [[ -e $extension || -L $extension ]]; then
    [[ ! -L $extension && -d $extension &&
       $(value CFBundleIdentifier "$extension/Info.plist") == "$host.PacketTunnel" ]] ||
        fail "Refusing to replace an unrelated $extension"
    mv "$extension" "$work/previous.appex"
fi
if ! mv "$staged" "$extension"; then
    if [[ -d $work/previous.appex ]]; then mv "$work/previous.appex" "$extension"; fi
    fail "Could not stage $extension"
fi
if [[ $extension_only == true ]]; then
    printf 'Prepared %s for %s. MyGo will sign it when bundling the host.\n' "$extension" "$platform"
    exit 0
fi

go tool mygo build -platform "$platform"
shopt -s nullglob
if [[ $platform == ios ]]; then
    archives=("$out"/ios-arm64/*.ipa)
    [[ ${#archives[@]} == 1 ]] || fail "Expected one iOS archive"
    ditto -x -k "${archives[0]}" "$work/unpacked"
    apps=("$work"/unpacked/Payload/*.app)
else
    apps=("$out"/ios-simulator/*.app)
fi
[[ ${#apps[@]} == 1 ]] || fail "Expected one iOS app"
app=${apps[0]}
provider="$app/PlugIns/PacketTunnel.appex"
check_extension "$provider"
[[ $(value CFBundleIdentifier "$app/Info.plist") == "$host" &&
   $(value CFBundleShortVersionString "$app/Info.plist") == "$version" &&
   $(value CFBundleVersion "$app/Info.plist") == "$build_number" ]] || fail "Host and provider do not match"

if [[ $platform == ios && $distribution == unsigned ]]; then
    printf 'Unsigned IPA. Both bundles need signing before installation.\n'
    exit 0
fi
codesign --verify --deep --strict "$app"
if [[ $platform == ios ]]; then
    # MyGo checks required host entitlement names. Check actual values on
    # both signatures too, since profiles can contain other groups/providers.
    has_claim() {
        /usr/libexec/PlistBuddy -c "Print :$1" "$work/claims.plist" |
            awk '{$1=$1; print}' | grep -Fx -- "$2" >/dev/null
    }
    for bundle in "$app" "$provider"; do
        [[ -s $bundle/embedded.mobileprovision ]] || fail "Missing profile in $bundle"
        codesign --display --entitlements - --xml "$bundle" > "$work/claims.plist"
        has_claim com.apple.developer.networking.networkextension packet-tunnel-provider ||
            fail "Missing packet-tunnel-provider entitlement in $bundle"
        has_claim com.apple.security.application-groups "group.$host" ||
            fail "Missing group.$host entitlement in $bundle"
    done
fi
printf 'Verified the embedded packet tunnel for %s.\n' "$platform"
