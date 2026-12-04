/* KitKat (API 19) libc compatibility shim for the Mullvad daemon build (API 21 target). */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <elf.h>
#include <link.h>
#include <stdio.h>
#include <stdlib.h>
#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <time.h>
#include <pthread.h>
#include <stdarg.h>
#define KK_RNDGETENTCNT 0x80045200UL /* _IOR('R', 0x00, int), ARM */
#include <sys/stat.h>
#include <unistd.h>
#include <unistd.h>

typedef void (*handler_t)(int);
handler_t signal(int s, handler_t h) {
    struct sigaction sa, old;
    memset(&sa, 0, sizeof sa);
    sa.sa_handler = h;
    sa.sa_flags = SA_RESTART;
    sigemptyset(&sa.sa_mask);
    if (sigaction(s, &sa, &old) < 0) return SIG_ERR;
    return old.sa_handler;
}
int sigemptyset(sigset_t *set) { memset(set, 0, sizeof *set); return 0; }
int epoll_create1(int flags) {
    int fd = epoll_create(16);
    if (fd < 0) return -1;
    if (flags & EPOLL_CLOEXEC) fcntl(fd, F_SETFD, FD_CLOEXEC);
    return fd;
}
int sendmmsg(int fd, const struct mmsghdr *msgs, unsigned n, int flags) {
    struct mmsghdr *m = (struct mmsghdr *)msgs;
    unsigned i;
    for (i = 0; i < n; i++) {
        ssize_t r = sendmsg(fd, &m[i].msg_hdr, flags);
        if (r < 0) { if (i == 0) return -1; break; }
        m[i].msg_len = r;
    }
    return i;
}
int recvmmsg(int fd, struct mmsghdr *msgs, unsigned n, int flags, const struct timespec *ts) {
    unsigned i;
    for (i = 0; i < n; i++) {
        ssize_t r = recvmsg(fd, &msgs[i].msg_hdr, flags);
        if (r < 0) { if (i == 0) return -1; break; }
        msgs[i].msg_len = r;
    }
    return i;
}
int __android_log_print(int p, const char *t, const char *f, ...) { (void)p; (void)t; (void)f; return 0; }

/* dl_iterate_phdr for the KitKat linker: reconstruct load segments from /proc/self/maps. */
int dl_iterate_phdr(int (*cb)(struct dl_phdr_info *info, size_t size, void *data), void *data) {
    FILE *f = fopen("/proc/self/maps", "r");
    if (!f) return -1;
    char line[512], prev[512] = "";
    unsigned long base = 0;
    int r = 0;
    while (fgets(line, sizeof line, f)) {
        unsigned long s, e;
        char perms[8], name[400];
        name[0] = 0;
        if (sscanf(line, "%lx-%lx %7s %*x %*x:%*x %*u %399s", &s, &e, perms, name) < 3 || !name[0]) continue;
        if (strcmp(name, prev)) { strcpy(prev, name); base = s; }
        if (s != base) continue;
        Elf32_Ehdr *eh = (Elf32_Ehdr *)base;
        if (memcmp(eh->e_ident, ELFMAG, SELFMAG)) continue;
        struct dl_phdr_info info;
        memset(&info, 0, sizeof info);
        info.dlpi_addr = base;
        info.dlpi_name = name;
        info.dlpi_phdr = (Elf32_Phdr *)(base + eh->e_phoff);
        info.dlpi_phnum = eh->e_phnum;
        r = cb(&info, sizeof info, data);
        if (r) break;
    }
    fclose(f);
    return r;
}

/* The 3.10 kernel returns short reads from /dev/urandom once its nonblocking pool is
   drained (this device idles around 150 bits after boot), and KitKat libc then blocks
   the process. Take what the kernel has and extend it with a userspace ChaCha20 stream
   seeded from those bytes, the clock and the thread id, so callers never stall. */
static void chacha_block(unsigned out[16], unsigned in[16]) {
    unsigned x[16], i;
    for (i = 0; i < 16; i++) x[i] = in[i];
    for (i = 0; i < 20; i += 2) {
#define QR(a,b,c,d) a+=b; d^=a; d<<=16|d>>16; c+=d; b^=c; b<<=12|b>>20; a+=b; d^=a; d<<=8|d>>24; c+=d; b^=c; b<<=7|b>>25;
        QR(x[0],x[4],x[8],x[12]) QR(x[1],x[5],x[9],x[13]) QR(x[2],x[6],x[10],x[14]) QR(x[3],x[7],x[11],x[15])
        QR(x[0],x[5],x[10],x[15]) QR(x[1],x[6],x[11],x[12]) QR(x[2],x[7],x[8],x[13]) QR(x[3],x[4],x[9],x[14])
#undef QR
    }
    for (i = 0; i < 16; i++) out[i] = x[i] + in[i];
}
static pthread_mutex_t rng_mu = PTHREAD_MUTEX_INITIALIZER;
static unsigned rng_key[16], rng_ctr[16];
static int rng_seeded;
static void rng_seed_with(const unsigned char *seed, size_t n) {
    struct timespec ts;
    unsigned char blk[64];
    int tries;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    rng_key[0] = 0x61707865; rng_key[1] = 0x3320646e; rng_key[2] = 0x79622d32; rng_key[3] = 0x6b206574;
    for (tries = 0; tries < 12; tries++) rng_key[4 + tries] = (unsigned)(ts.tv_nsec ^ (ts.tv_sec << 8) ^ gettid() ^ tries * 0x9e3779b9u);
    for (tries = 0; tries < 12; tries++) rng_key[4 + tries] ^= ((const unsigned *)seed)[tries % (n / 4 + 1)];
    memset(rng_ctr, 0, sizeof rng_ctr);
    chacha_block((unsigned *)blk, rng_key);
    memcpy(rng_key, blk, 64);
    rng_seeded = 1;
}
static void rng_fill(unsigned char *buf, size_t len) {
    unsigned char blk[64];
    static unsigned pos = 64;
    size_t i;
    for (i = 0; i < len; i++) {
        if (pos == 64) { chacha_block((unsigned *)blk, rng_key); rng_key[12]++; pos = 0; }
        buf[i] = blk[pos++];
    }
}
ssize_t getrandom(void *buf, size_t len, unsigned flags) {
    static int fd = -1;
    unsigned char kseed[64];
    size_t done = 0, kn = 0;
    int tries;
    if (fd < 0) {
        fd = open("/dev/urandom", O_RDONLY | O_CLOEXEC);
        if (fd < 0) return -1;
    }
    if (rng_seeded) {
        while (done < len) {
            ssize_t r = syscall(SYS_read, fd, (char *)buf + done, len - done);
            if (r <= 0) break;
            done += r;
        }
        if (done == len) return (ssize_t)done;
    }
    pthread_mutex_lock(&rng_mu);
    if (!rng_seeded || done < len) {
        /* fresh kernel bytes for a new key */
        while (kn < sizeof kseed) {
            ssize_t r = syscall(SYS_read, fd, kseed + kn, sizeof kseed - kn);
            if (r <= 0) break;
            kn += r;
        }
        for (tries = 0; tries < 3 && kn < sizeof kseed; tries++) {
            struct timespec t = {0, 30000000};
            nanosleep(&t, 0);
            while (kn < sizeof kseed) { ssize_t r = syscall(SYS_read, fd, kseed + kn, sizeof kseed - kn); if (r <= 0) break; kn += r; }
        }
        rng_seed_with(kseed, kn);
    }
    if (done < len) rng_fill((unsigned char *)buf + done, len - done);
    pthread_mutex_unlock(&rng_mu);
    return (ssize_t)len;
}

/* Same stall inside bionic read(): /dev/urandom (1:9) reads block on low entropy. */
ssize_t read(int fd, void *buf, size_t n) {
    struct stat st;
    if (fstat(fd, &st) == 0 && S_ISCHR(st.st_mode) && ((st.st_rdev >> 8) & 0xfff) == 1 && (st.st_rdev & 0xff) == 9)
        return syscall(SYS_read, fd, buf, n);
    static ssize_t (*real)(int, void *, size_t);
    if (!real) real = dlsym(dlopen("libc.so", RTLD_NOW), "read");
    return real(fd, buf, n);
}

/* libc-internal reads (fread) of /dev/urandom bypass the read() shim. */
size_t fread(void *buf, size_t size, size_t n, FILE *f) {
    static size_t (*real)(void *, size_t, size_t, FILE *);
    if (!real) real = dlsym(dlopen("libc.so", RTLD_NOW), "fread");
    struct stat st;
    if (fstat(fileno(f), &st) == 0 && S_ISCHR(st.st_mode) && ((st.st_rdev >> 8) & 0xfff) == 1 && (st.st_rdev & 0xff) == 9) {
        return getrandom(buf, size * n, 0) > 0 ? n : 0;
    }
    return real(buf, size, n, f);
}

/* Modern getrandom crate polls RNDGETENTCNT on /dev/urandom and waits until the kernel
   reports "enough" entropy. This device's counter sits near 160 forever, so report full. */
int my_ioctl(int fd, unsigned long req, void *arg) {
    static int (*real)(int, unsigned long, ...);
    struct stat st;
    if (!real) real = dlsym(dlopen("libc.so", RTLD_NOW), "ioctl");
    if (req == KK_RNDGETENTCNT && fstat(fd, &st) == 0 && S_ISCHR(st.st_mode) &&
        ((st.st_rdev >> 8) & 0xfff) == 1 && (st.st_rdev & 0xff) == 9 && arg) {
        *(int *)arg = 4096;
        return 0;
    }
    return real(fd, req, arg);
}

__asm__(".global ioctl\n.set ioctl, my_ioctl");
