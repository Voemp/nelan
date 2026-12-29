#include "nelan.h"
#include <stdlib.h>
#include <string.h>

char *NelanCall(const char *json) { return strdup(json); }
void NelanFree(char *response) { free(response); }
void NelanSetProtect(int (*callback)(int fd)) { (void)callback; }
