#include <jni.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "nelan.h"

// Only the :vpn process loads this DSO. The session queue serializes changes
// to the callback, but any core thread can use it while a session is alive.
static JavaVM *vm;
static pthread_mutex_t lock = PTHREAD_MUTEX_INITIALIZER;
static jobject vpn;
static jmethodID protect_method;

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *jvm, void *reserved) {
    (void)reserved;
    vm = jvm;
    return JNI_VERSION_1_6;
}

static int protect_vpn(int fd) {
    JNIEnv *env = NULL;
    int attached = 0;
    jint state = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    if (state == JNI_EDETACHED) {
        if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) return 0;
        attached = 1;
    } else if (state != JNI_OK) {
        return 0;
    }

    // Do not hold the lock across a call into the Android framework.
    pthread_mutex_lock(&lock);
    jobject service = vpn ? (*env)->NewLocalRef(env, vpn) : NULL;
    jmethodID method = protect_method;
    pthread_mutex_unlock(&lock);
    jboolean ok = JNI_FALSE;
    if (service) {
        ok = (*env)->CallBooleanMethod(env, service, method, (jint)fd);
        (*env)->DeleteLocalRef(env, service);
    }
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        ok = JNI_FALSE;
    }
    if (attached) (*vm)->DetachCurrentThread(vm);
    return ok == JNI_TRUE;
}

// Root routing rules exclude our own UID. Reject any socket whose ownership
// does not prove this exemption. Root mode never calls VpnService.protect.
static int protect_root(int fd) {
    struct stat st;
    return fstat(fd, &st) == 0 && S_ISSOCK(st.st_mode) && st.st_uid == geteuid();
}

JNIEXPORT jboolean JNICALL
Java_nelan_internal_mobile_androidvpn_CoreJNI_setProtect(JNIEnv *env, jobject self,
                                                        jobject service, jboolean root) {
    (void)self;
    jobject ref = NULL;
    jmethodID method = NULL;
    if (service) {
        if (root) return JNI_FALSE;
        jclass cls = (*env)->GetObjectClass(env, service);
        if (!cls) return JNI_FALSE;
        method = (*env)->GetMethodID(env, cls, "protect", "(I)Z");
        (*env)->DeleteLocalRef(env, cls);
        if (!method) return JNI_FALSE;
        ref = (*env)->NewGlobalRef(env, service);
        if (!ref) return JNI_FALSE;
    }
    pthread_mutex_lock(&lock);
    jobject old = vpn;
    vpn = ref;
    protect_method = method;
    pthread_mutex_unlock(&lock);
    if (old) (*env)->DeleteGlobalRef(env, old);
    NelanSetProtect(root ? protect_root : ref ? protect_vpn : NULL);
    return JNI_TRUE;
}

// JNI strings use modified UTF-8. Byte arrays preserve exact YAML, including
// supplementary code points, which the reviewed revision authenticates.
JNIEXPORT jbyteArray JNICALL
Java_nelan_internal_mobile_androidvpn_CoreJNI_call(JNIEnv *env, jobject self, jbyteArray in) {
    (void)self;
    if (!in) return NULL;
    jsize n = (*env)->GetArrayLength(env, in);
    char *request = malloc((size_t)n + 1);
    if (!request) return NULL;
    (*env)->GetByteArrayRegion(env, in, 0, n, (jbyte *)request);
    if ((*env)->ExceptionCheck(env) || memchr(request, 0, (size_t)n)) {
        free(request);
        return NULL;
    }
    request[n] = 0;
    char *response = NelanCall(request);
    free(request);
    if (!response) return NULL;
    size_t size = strlen(response);
    jbyteArray out = size <= INT32_MAX ? (*env)->NewByteArray(env, (jsize)size) : NULL;
    if (out) (*env)->SetByteArrayRegion(env, out, 0, (jsize)size, (const jbyte *)response);
    NelanFree(response);
    return out;
}
