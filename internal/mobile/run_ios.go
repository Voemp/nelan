package mobile

import "nelan/internal/mobile/iosvpn"

// Import only the module the target's MyGo host can load.
var nativeExchange transport = iosvpn.Call
