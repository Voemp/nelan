/* Link this host-only smoke test against a c-shared build, using ONLY the
 * public header. Run in a private temporary directory. No external traffic. */
#include "nelan.h"

#include <stdio.h>
#include <string.h>

#define CHECK(x) do { \
    if (!(x)) { \
        fprintf(stderr, "ABI test failed at line %d\n", __LINE__); \
        return 1; \
    } \
} while (0)

static int deny(int fd) {
    (void)fd;
    return 0;
}

int main(int argc, char **argv) {
    CHECK(argc == 2);
    /* The runner supplies an absolute JSON-escaped temporary directory. */
    const char *source = "ipv6: false\\ndns: {enable: true, enhanced-mode: fake-ip, "
                         "use-system-hosts: false, nameserver: [rcode://refused]}\\nrules: ['MATCH,REJECT']";
    char request[8192];
    snprintf(request, sizeof(request), "{\"op\":\"review\",\"yaml\":\"%s\"}", source);
    char *review = NelanCall(request);
    CHECK(review && strstr(review, "\"ok\":true"));
    const char *field = "\"revision\":\"";
    const char *revision = strstr(review, field);
    CHECK(revision && strlen(revision) > strlen(field) + 64 && revision[strlen(field) + 64] == '"');
    snprintf(request, sizeof(request),
        "{\"op\":\"start\",\"mode\":\"packet\",\"revision\":\"%.64s\",\"home\":\"%s\",\"yaml\":\"%s\"}",
        revision + strlen(field), argv[1], source);
    NelanFree(review);

    uint8_t data[1400] = {0};
    CHECK(NelanReadPacket(data, sizeof(data), 0) == -1);
    NelanSetProtect(deny);
    char *response = NelanCall(request);
    CHECK(response && strstr(response, "\"ok\":true") && strstr(response, "\"running\":true"));
    NelanFree(response);
    CHECK(NelanWritePacket(data, sizeof(data)) == -2);
    CHECK(NelanReadPacket(data, 1, 0) == -2);
    CHECK(NelanReadPacket(data, sizeof(data), 1) == 0);
    /* Valid IPv4 framing with an unsupported protocol is a harmless drop. */
    const uint8_t icmp[] = {0x45,0,0,20,0,0,0,0,64,1,0,0,198,18,0,1,192,0,2,3};
    CHECK(NelanWritePacket(icmp, sizeof(icmp)) == 0);
    /* A real DNS request for echo.test through the packetFlow interface.
     * Its reply must be generated locally by the in-memory fake-IP pool. */
    const uint8_t query[] = {
        0x45,0,0,55,0,0,0,0,64,17,0xee,0x8e,198,18,0,1,198,18,0,2,
        0xca,0xfe,0,53,0,35,0,0,
        0x56,0x78,1,0,0,1,0,0,0,0,0,0,
        4,'e','c','h','o',4,'t','e','s','t',0,0,1,0,1
    };
    CHECK(NelanWritePacket(query, sizeof(query)) == (int)sizeof(query));
    int n = NelanReadPacket(data, sizeof(data), 2000);
    CHECK(n > (int)sizeof(query) && data[0] == 0x45 && data[9] == 17);
    CHECK(!memcmp(data + 12, query + 16, 4) && !memcmp(data + 16, query + 12, 4));
    CHECK(data[21] == 53 && data[22] == 0xca && data[23] == 0xfe);
    CHECK(data[28] == 0x56 && data[29] == 0x78 && (data[30] & 0x80) && data[35] == 1);
    response = NelanCall("{\"op\":\"stop\"}");
    CHECK(response && strstr(response, "\"running\":false"));
    NelanFree(response);
    NelanSetProtect(NULL);
    CHECK(NelanWritePacket(data, sizeof(data)) == -1);
    CHECK(NelanReadPacket(data, sizeof(data), 0) == -1);
    NelanFree(NULL);
    puts("C ABI review/start/read/write/stop OK");
    return 0;
}
