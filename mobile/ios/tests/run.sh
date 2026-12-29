#!/bin/bash
# macOS, local files only. No provisioning profile, VPN or installed app.
set -euo pipefail
cd "$(dirname "$0")/../../.."
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
shared=internal/mobile/iosvpn/ios
provider=mobile/ios/PacketTunnel
plutil -lint -- mobile/ios/PacketTunnel.xcodeproj/project.pbxproj \
    "$provider/Info.plist" "$provider/PacketTunnel.entitlements" "$provider/PrivacyInfo.xcprivacy"
xcrun --sdk macosx swiftc -swift-version 5 "$shared/NelanProtocol.swift" "$shared/NelanExchange.swift" \
    mobile/ios/tests/ProtocolChecks.swift -o "$work/protocol"
"$work/protocol"
xcrun --sdk macosx swiftc -swift-version 5 "$shared/NelanProtocol.swift" \
    "$provider/NelanCore.swift" "$provider/PacketPump.swift" \
    mobile/ios/tests/PacketChecks.swift -o "$work/packets"
"$work/packets"
(
    cd mobile/core
    CGO_ENABLED=1 go build -mod=readonly -trimpath -buildvcs=false -tags=with_gvisor \
        -buildmode=c-archive -o "$work/libnelan.a" ./cmd/nelan
)
xcrun --sdk macosx swiftc -swift-version 5 -import-objc-header mobile/core/include/nelan.h \
    "$shared/NelanProtocol.swift" "$provider/NelanCore.swift" "$provider/PacketPump.swift" \
    mobile/ios/tests/CoreChecks.swift "$work/libnelan.a" -lresolv \
    -framework Network -framework SystemConfiguration -framework Security -framework CoreFoundation \
    -o "$work/core"
"$work/core"
