#ifndef NELAN_MOBILE_CORE_H
#define NELAN_MOBILE_CORE_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* All strings are NUL-terminated UTF-8. Free each response once with NelanFree. */
char *NelanCall(const char *request);
void NelanFree(char *response);

/* Android only. Keep this function valid until stop returns, then clear it.
 * It runs synchronously on Go worker threads. Never call NelanCall or
 * NelanSetProtect from it. Return 1 only if VpnService.protect succeeded. */
typedef int (*NelanProtect)(int fd);
void NelanSetProtect(NelanProtect callback);

/* Packet mode only. One raw IPv4 datagram per call, no address family prefix.
 * Write returns length when submitted to the stack, 0 for a policy drop
 * (unsupported protocol, reserved destination or paused ingress), -1 when
 * stopped, -2 for invalid arguments, malformed framing or a source other
 * than 198.18.0.1. A policy drop does not end the packetFlow read loop. */
int NelanWritePacket(const uint8_t *packet, int length);

/* Read returns the packet length, 0 on timeout, -1 when stopped and -2 for
 * invalid arguments. Use capacity >= 1400, timeoutMS in 0..60000 (0 polls).
 * Read off the main queue. Stop wakes blocked readers. */
int NelanReadPacket(uint8_t *packet, int capacity, int timeoutMS);

#ifdef __cplusplus
}
#endif

#endif
