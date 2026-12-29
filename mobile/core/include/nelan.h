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
 * It runs on Go worker threads. Return 1 only if VpnService.protect succeeded. */
typedef int (*NelanProtect)(int fd);
void NelanSetProtect(NelanProtect callback);

/* Packet mode only. One raw IPv4 datagram per call, no address family prefix.
 * Return byte count, 0 for a read timeout or a negative value on error.
 * Use a buffer of at least 1400 bytes and read off the main queue. */
int NelanWritePacket(const uint8_t *packet, int length);
int NelanReadPacket(uint8_t *packet, int capacity, int timeoutMS);

#ifdef __cplusplus
}
#endif

#endif
