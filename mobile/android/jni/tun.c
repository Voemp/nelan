#include <errno.h>
#include <fcntl.h>
#include <jni.h>
#include <linux/capability.h>
#include <linux/if.h>
#include <linux/if_tun.h>
#include <sys/ioctl.h>
#include <sys/syscall.h>
#include <unistd.h>

// No su, shell or permission request. This mode requires a deployment where
// the service process already holds effective CAP_NET_ADMIN.
static int can_manage_network(void) {
    struct __user_cap_header_struct header = { .version = _LINUX_CAPABILITY_VERSION_3 };
    struct __user_cap_data_struct caps[_LINUX_CAPABILITY_U32S_3] = {0};
    return syscall(__NR_capget, &header, caps) == 0 &&
           (caps[CAP_TO_INDEX(CAP_NET_ADMIN)].effective & CAP_TO_MASK(CAP_NET_ADMIN));
}

JNIEXPORT jboolean JNICALL
Java_nelan_internal_mobile_androidvpn_CoreJNI_rootAvailable(JNIEnv *env, jobject self) {
    (void)env;
    (void)self;
    return can_manage_network() ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jint JNICALL
Java_nelan_internal_mobile_androidvpn_CoreJNI_openRootTun(JNIEnv *env, jobject self) {
    (void)env;
    (void)self;
    if (!can_manage_network()) return -EPERM;
    int flags = O_RDWR | O_NONBLOCK | O_CLOEXEC;
    int fd = open("/dev/tun", flags);
    if (fd < 0 && errno == ENOENT) fd = open("/dev/net/tun", flags);
    if (fd < 0) return -errno;
    // Never attach to an existing interface. No persistence: after a crash
    // the kernel removes the interface and its routes with the last fd.
    struct ifreq request = { .ifr_name = "nelan0" };
    request.ifr_flags = (short)(IFF_TUN | IFF_NO_PI | IFF_TUN_EXCL);
    if (ioctl(fd, TUNSETIFF, &request) < 0) {
        int error = errno;
        close(fd);
        return -error;
    }
    return fd;
}
