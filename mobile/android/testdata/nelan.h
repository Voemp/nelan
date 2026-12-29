// Link-only fixture for the Android NDK smoke check. Never in an app build.
#pragma once
char *NelanCall(const char *requestUTF8JSON);
void NelanFree(char *response);
void NelanSetProtect(int (*callback)(int fd));
