package mobile

import "nelan/internal/mobile/androidvpn"

// Import only the module the target's MyGo host can load.
var nativeExchange transport = androidvpn.Call
