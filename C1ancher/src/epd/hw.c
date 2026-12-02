#define _GNU_SOURCE 1

#include "epd/epd.h"

#include "platform/app_lease.h"
#include "security/sha256.h"

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/utsname.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#define PIN_CS   (1U << 28)
#define PIN_SCK  (1U << 31)
#define PIN_MOSI (1U << 30)
#define PIN_DC   (1U << 25)
#define PIN_RST  (1U << 17)
#define PIN_BUSY (1U << 26)
#define PIN_OUT  (PIN_CS | PIN_SCK | PIN_MOSI | PIN_DC | PIN_RST)

#define SYSFS_FAST_REFRESH_ONLY "/sys/devices/platform/e0266a128/epaper/fast_refresh_only"
#define SYSFS_REFRESH           "/sys/devices/platform/e0266a128/epaper/refresh"

static const c1_epd_kernel_profile k_profiles[] = {
    {
        "e0266a128-5.10.186-v1",
        0x703000ULL,
        6144U,
        0x74e18da6U,
        0x954fa4ULL,
        0x10010000ULL
    }
};

typedef struct {
    volatile int touched;
    volatile int hv_on;
    volatile int asleep;
} guard_shared_state;

struct c1_epd_hw {
    int mem_fd;
    int lease_fd;
    bool owns_lease;
    int hb_fd;
    pid_t guard_pid;
    volatile uint32_t *gpio;
    guard_shared_state *shared;
    const c1_epd_kernel_profile *profile;
    int last_mosi;
    int restoring;
    volatile sig_atomic_t *abort_flag;
    c1_epd_bus bus;
};

static volatile sig_atomic_t g_sig_abort;

static void on_term_signal(int signo)
{
    (void)signo;
    g_sig_abort = 1;
}

static void set_error(char *buf, size_t size, const char *fmt, ...)
{
    va_list args;
    if (buf == NULL || size == 0U) return;
    va_start(args, fmt);
    (void)vsnprintf(buf, size, fmt, args);
    va_end(args);
}

static uint64_t now_mono_us(void)
{
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) return 0ULL;
    return (uint64_t)ts.tv_sec * 1000000ULL + (uint64_t)ts.tv_nsec / 1000ULL;
}

static uint64_t now_mono_ns(void)
{
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) return 0ULL;
    return (uint64_t)ts.tv_sec * 1000000000ULL + (uint64_t)ts.tv_nsec;
}

static void sleep_us_exact(uint32_t us)
{
    struct timespec req;
    req.tv_sec = (time_t)(us / 1000000U);
    req.tv_nsec = (long)(us % 1000000U) * 1000L;
    while (nanosleep(&req, &req) != 0 && errno == EINTR) {
    }
}

static void write_sysfs_char(const char *path, char ch)
{
    int fd = open(path, O_WRONLY | O_CLOEXEC);
    if (fd >= 0) {
        ssize_t ignored = write(fd, &ch, 1U);
        (void)ignored;
        (void)close(fd);
    }
}

static void raw_pin(volatile uint32_t *gpio, uint32_t mask, int high)
{
    gpio[(high ? 0x44U : 0x48U) / 4U] = mask;
    __sync_synchronize();
}

static void raw_delay_ns(uint32_t ns)
{
    uint64_t end;
    if (ns == 0U) return;
    end = now_mono_ns() + (uint64_t)ns;
    while (now_mono_ns() < end) {
    }
}

static void raw_byte_out(c1_epd_hw *hw, uint8_t v)
{
    volatile uint32_t *gpio = hw->gpio;
    if (hw->restoring) {
        unsigned i;
        for (i = 0U; i < 8U; ++i) {
            raw_pin(gpio, PIN_MOSI, (v & 0x80U) != 0U);
            raw_delay_ns(1000U);
            raw_pin(gpio, PIN_SCK, 1);
            raw_delay_ns(1000U);
            raw_pin(gpio, PIN_SCK, 0);
            v = (uint8_t)(v << 1);
        }
        hw->last_mosi = -1;
        return;
    }
    {
        int first = (v & 128U) != 0U;
        if (first != hw->last_mosi) {
            raw_pin(gpio, PIN_MOSI, first);
            hw->last_mosi = first;
        }
#define C1_CLOCK_PREP(mask)                                                \
    do {                                                                   \
        raw_pin(gpio, PIN_SCK, 1);                                         \
        if ((v & (mask)) == 0U) {                                          \
            raw_pin(gpio, PIN_SCK | PIN_MOSI, 0);                          \
            hw->last_mosi = 0;                                             \
        } else {                                                           \
            raw_pin(gpio, PIN_SCK, 0);                                     \
            if (!hw->last_mosi) {                                          \
                raw_pin(gpio, PIN_MOSI, 1);                                \
                hw->last_mosi = 1;                                         \
            }                                                              \
        }                                                                  \
    } while (0)
        C1_CLOCK_PREP(64U);
        C1_CLOCK_PREP(32U);
        C1_CLOCK_PREP(16U);
        C1_CLOCK_PREP(8U);
        C1_CLOCK_PREP(4U);
        C1_CLOCK_PREP(2U);
        C1_CLOCK_PREP(1U);
        raw_pin(gpio, PIN_SCK, 1);
        raw_pin(gpio, PIN_SCK, 0);
#undef C1_CLOCK_PREP
    }
}

static void send_hb(c1_epd_hw *hw)
{
    if (hw->hb_fd >= 0) {
        char c = 'H';
        ssize_t ignored = write(hw->hb_fd, &c, 1U);
        (void)ignored;
    }
}

static int bus_write_cb(void *ctx, uint8_t cmd, const uint8_t *data, size_t len)
{
    c1_epd_hw *hw = (c1_epd_hw *)ctx;
    volatile uint32_t *gpio = hw->gpio;
    size_t i;

    raw_pin(gpio, PIN_CS, 1);
    raw_pin(gpio, PIN_SCK, 0);
    raw_pin(gpio, PIN_DC, 0);
    raw_pin(gpio, PIN_CS, 0);
    if (hw->restoring) raw_delay_ns(1000U);
    raw_byte_out(hw, cmd);
    raw_pin(gpio, PIN_CS, 1);

    if (data != NULL && len > 0U) {
        raw_pin(gpio, PIN_DC, 1);
        raw_pin(gpio, PIN_CS, 0);
        for (i = 0U; i < len; ++i) {
            raw_byte_out(hw, data[i]);
            if ((i & 1023U) == 0U) send_hb(hw);
        }
        raw_pin(gpio, PIN_CS, 1);
    }
    return 0;
}

static void bus_reset_cb(void *ctx)
{
    c1_epd_hw *hw = (c1_epd_hw *)ctx;
    raw_pin(hw->gpio, PIN_CS, 1);
    raw_pin(hw->gpio, PIN_SCK, 0);
    raw_pin(hw->gpio, PIN_RST, 0);
    sleep_us_exact(2000U);
    raw_pin(hw->gpio, PIN_RST, 1);
    sleep_us_exact(2000U);
    hw->last_mosi = -1;
}

static int bus_busy_cb(void *ctx)
{
    c1_epd_hw *hw = (c1_epd_hw *)ctx;
    return (hw->gpio[0] & PIN_BUSY) != 0U ? 1 : 0;
}

static uint64_t bus_time_us_cb(void *ctx)
{
    (void)ctx;
    return now_mono_us();
}

static void bus_sleep_us_cb(void *ctx, uint32_t us)
{
    c1_epd_hw *hw = (c1_epd_hw *)ctx;
    send_hb(hw);
    sleep_us_exact(us);
}

static void bus_heartbeat_cb(void *ctx)
{
    send_hb((c1_epd_hw *)ctx);
}

static int bus_should_abort_cb(void *ctx)
{
    c1_epd_hw *hw = (c1_epd_hw *)ctx;
    return (hw->abort_flag != NULL && *hw->abort_flag != 0) ? 1 : 0;
}

static void bus_power_state_cb(void *ctx, int touched, int hv_on, int asleep)
{
    c1_epd_hw *hw = (c1_epd_hw *)ctx;
    if (hw->shared != NULL) {
        if (touched) hw->shared->touched = 1;
        hw->shared->hv_on = hv_on;
        hw->shared->asleep = asleep;
        __sync_synchronize();
    }
}

static void emergency_safe_sleep(c1_epd_hw *hw)
{
    if (hw->shared != NULL && hw->shared->touched && !hw->shared->asleep) {
        uint64_t start = now_mono_us();
        while ((hw->gpio[0] & PIN_BUSY) != 0U && now_mono_us() - start < 5000000ULL) {
            sleep_us_exact(2000U);
        }
        if (hw->shared->hv_on) {
            static const uint8_t border = 0x80;
            static const uint8_t mode_off = 0x03;
            (void)bus_write_cb(hw, 0x3c, &border, 1U);
            (void)bus_write_cb(hw, 0x22, &mode_off, 1U);
            (void)bus_write_cb(hw, 0x20, NULL, 0U);
            start = now_mono_us();
            sleep_us_exact(2000U);
            while ((hw->gpio[0] & PIN_BUSY) != 0U && now_mono_us() - start < 5000000ULL) {
                sleep_us_exact(2000U);
            }
            hw->shared->hv_on = 0;
        }
        {
            static const uint8_t sleep_val = 0x01;
            (void)bus_write_cb(hw, 0x10, &sleep_val, 1U);
            raw_pin(hw->gpio, PIN_CS, 1);
            hw->shared->asleep = 1;
        }
    }
    write_sysfs_char(SYSFS_FAST_REFRESH_ONLY, '0');
    write_sysfs_char(SYSFS_REFRESH, '1');
}

static int compute_mem_fnv1a(int mem_fd, uint64_t addr, size_t len, uint32_t *out_hash)
{
    uint8_t buf[6144];
    uint32_t h = 2166136261U;
    size_t i;

    if (len > sizeof(buf)) return -1;
    if (pread(mem_fd, buf, len, (off_t)addr) != (ssize_t)len) return -1;
    for (i = 0U; i < len; ++i) {
        h = (h ^ (uint32_t)buf[i]) * 16777619U;
    }
    *out_hash = h;
    return 0;
}

static const c1_epd_kernel_profile *match_profile(int mem_fd, uint32_t *observed_hash)
{
    size_t i;
    uint32_t first_hash = 0U;
    bool have_first = false;

    for (i = 0U; i < sizeof(k_profiles) / sizeof(k_profiles[0]); ++i) {
        uint32_t h = 0U;
        if (compute_mem_fnv1a(mem_fd, k_profiles[i].hash_addr, k_profiles[i].hash_len, &h) == 0) {
            if (!have_first) {
                first_hash = h;
                have_first = true;
            }
            if (h == k_profiles[i].expected_hash) {
                if (observed_hash != NULL) *observed_hash = h;
                return &k_profiles[i];
            }
        }
    }
    if (observed_hash != NULL) *observed_hash = first_hash;
    return NULL;
}

static bool check_gpio_mux(const volatile uint32_t *gpio, uint32_t *r10, uint32_t *r20, uint32_t *r30)
{
    uint32_t all = PIN_OUT | PIN_BUSY;
    uint32_t v10 = gpio[0x10U / 4U];
    uint32_t v20 = gpio[0x20U / 4U];
    uint32_t v30 = gpio[0x30U / 4U];
    if (r10 != NULL) *r10 = v10;
    if (r20 != NULL) *r20 = v20;
    if (r30 != NULL) *r30 = v30;
    return ((v10 & all) == 0U && (v20 & all) == all && (v30 & all) == PIN_BUSY);
}

int c1_epd_hw_probe(c1_epd_probe_result *result)
{
    struct utsname uts;
    int mem_fd;
    const c1_epd_kernel_profile *prof;
    volatile uint32_t *gpio;
    uint64_t gpio_base;

    if (result == NULL) return -1;
    memset(result, 0, sizeof(*result));
    result->busy = -1;

    if (uname(&uts) == 0) {
        (void)snprintf(result->uname_release, sizeof(result->uname_release), "%s", uts.release);
        (void)snprintf(result->uname_version, sizeof(result->uname_version), "%s", uts.version);
    }

    mem_fd = open("/dev/mem", O_RDONLY | O_SYNC | O_CLOEXEC);
    if (mem_fd < 0) {
        (void)snprintf(result->reason, sizeof(result->reason), "open /dev/mem: %s", strerror(errno));
        return -1;
    }
    result->mem_readable = true;

    prof = match_profile(mem_fd, &result->observed_hash);
    if (prof != NULL) {
        result->hash_matched = true;
        result->profile_name = prof->name;
        gpio_base = prof->gpio_pa_base;
        if (pread(mem_fd, &result->disp_active, sizeof(result->disp_active),
                  (off_t)prof->disp_active_addr) != (ssize_t)sizeof(result->disp_active)) {
            result->disp_active = 0xffffffffU;
        }
    } else {
        gpio_base = k_profiles[0].gpio_pa_base;
        (void)snprintf(result->reason, sizeof(result->reason),
                       "kernel fingerprint 0x%08x not in whitelist", result->observed_hash);
    }

    gpio = mmap(NULL, 4096U, PROT_READ, MAP_SHARED, mem_fd, (off_t)gpio_base);
    if (gpio == MAP_FAILED) {
        (void)snprintf(result->reason, sizeof(result->reason), "mmap gpio: %s", strerror(errno));
        (void)close(mem_fd);
        return -1;
    }
    result->mux_ok = check_gpio_mux(gpio, &result->r10, &result->r20, &result->r30);
    result->busy = (gpio[0] & PIN_BUSY) != 0U ? 1 : 0;
    (void)munmap((void *)(uintptr_t)gpio, 4096U);
    (void)close(mem_fd);

    if (result->hash_matched && !result->mux_ok) {
        (void)snprintf(result->reason, sizeof(result->reason),
                       "gpio mux mismatch r10=0x%08x r20=0x%08x r30=0x%08x",
                       result->r10, result->r20, result->r30);
    }
    result->supported = result->hash_matched && result->mux_ok;
    if (result->supported) {
        (void)snprintf(result->reason, sizeof(result->reason), "ok");
    }
    return 0;
}

static bool verify_inherited_lease(int fd)
{
    struct stat fd_st;
    struct stat path_st;

    if (fd < 0) return false;
    if (fstat(fd, &fd_st) != 0 || lstat(C1_APP_LEASE_PATH, &path_st) != 0) return false;
    if (!S_ISREG(path_st.st_mode) || path_st.st_nlink != 1 ||
        path_st.st_uid != geteuid() || (path_st.st_mode & 0777U) != 0600U) {
        return false;
    }
    if (fd_st.st_dev != path_st.st_dev || fd_st.st_ino != path_st.st_ino) {
        return false;
    }
    /* Proves (1) someone currently holds LOCK_EX on the lease file AND
     * (2) `fd` refers to that exact open file description. */
    if (!c1_app_lease_active()) return false;
    return flock(fd, LOCK_EX | LOCK_NB) == 0;
}

static int wait_kernel_quiet(c1_epd_hw *hw)
{
    uint64_t start = now_mono_us();
    uint64_t quiet = start;

    while (now_mono_us() - start < 8000000ULL) {
        uint32_t active = 1U;
        if (pread(hw->mem_fd, &active, sizeof(active), (off_t)hw->profile->disp_active_addr) !=
            (ssize_t)sizeof(active)) {
            return -1;
        }
        /* Kernel disp_proc leaves BUSY HIGH during deep sleep (0x10 0x01),
         * so kernel quietness is determined by disp_active_addr == 0. */
        if (active != 0U) {
            quiet = now_mono_us();
        }
        if (now_mono_us() - quiet >= 250000ULL) {
            return 0;
        }
        send_hb(hw);
        sleep_us_exact(10000U);
    }
    return -1;
}

static pid_t spawn_watchdog(c1_epd_hw *hw)
{
    int p[2];
    pid_t parent = getpid();
    pid_t child;

    if (pipe(p) != 0) return -1;
    if (fcntl(p[0], F_SETFD, FD_CLOEXEC) != 0 || fcntl(p[1], F_SETFD, FD_CLOEXEC) != 0 ||
        fcntl(p[0], F_SETFL, O_NONBLOCK) != 0 || fcntl(p[1], F_SETFL, O_NONBLOCK) != 0) {
        (void)close(p[0]);
        (void)close(p[1]);
        return -1;
    }

    child = fork();
    if (child < 0) {
        (void)close(p[0]);
        (void)close(p[1]);
        return -1;
    }
    if (child == 0) {
        struct pollfd pfd;
        char buf[512];
        (void)close(p[1]);
        hw->hb_fd = -1;
        hw->restoring = 1;
        (void)signal(SIGTERM, SIG_IGN);
        (void)signal(SIGINT, SIG_IGN);
        (void)signal(SIGHUP, SIG_IGN);
        pfd.fd = p[0];
        pfd.events = POLLIN | POLLHUP;
        pfd.revents = 0;
        for (;;) {
            int r = poll(&pfd, 1U, 8000);
            if (r < 0 && errno == EINTR) continue;
            if (r <= 0) {
                (void)kill(parent, SIGKILL);
                break;
            }
            {
                ssize_t n = read(p[0], buf, sizeof(buf));
                if (n == 0) break;
                if (n < 0 && errno != EAGAIN && errno != EINTR) break;
            }
        }
        sleep_us_exact(50000U);
        emergency_safe_sleep(hw);
        (void)close(p[0]);
        _exit(0);
    }

    (void)close(p[0]);
    hw->hb_fd = p[1];
    return child;
}

c1_epd_hw *c1_epd_hw_open(int inherited_lease_fd, char *error, size_t error_size)
{
    c1_epd_hw *hw = (c1_epd_hw *)calloc(1U, sizeof(*hw));
    uint32_t observed_hash = 0U;

    if (hw == NULL) {
        set_error(error, error_size, "out of memory");
        return NULL;
    }
    hw->mem_fd = -1;
    hw->lease_fd = -1;
    hw->hb_fd = -1;
    hw->guard_pid = -1;
    hw->last_mosi = -1;

    if (inherited_lease_fd >= 0) {
        if (!verify_inherited_lease(inherited_lease_fd)) {
            set_error(error, error_size, "inherited app_lease fd rejected");
            goto fail;
        }
        hw->lease_fd = inherited_lease_fd;
        hw->owns_lease = false;
    } else {
        int attempt;
        for (attempt = 0; attempt < 50; ++attempt) {
            hw->lease_fd = c1_app_lease_acquire();
            if (hw->lease_fd >= 0) break;
            if (errno != EWOULDBLOCK && errno != EAGAIN) break;
            sleep_us_exact(20000U);
        }
        if (hw->lease_fd < 0) {
            set_error(error, error_size, "acquire app_lease failed: %s", strerror(errno));
            goto fail;
        }
        hw->owns_lease = true;
    }

    hw->mem_fd = open("/dev/mem", O_RDWR | O_SYNC | O_CLOEXEC);
    if (hw->mem_fd < 0) {
        set_error(error, error_size, "open /dev/mem failed: %s", strerror(errno));
        goto fail;
    }

    hw->profile = match_profile(hw->mem_fd, &observed_hash);
    if (hw->profile == NULL) {
        set_error(error, error_size, "kernel fingerprint 0x%08x not in whitelist", observed_hash);
        goto fail;
    }

    hw->gpio = mmap(NULL, 4096U, PROT_READ | PROT_WRITE, MAP_SHARED,
                    hw->mem_fd, (off_t)hw->profile->gpio_pa_base);
    if (hw->gpio == MAP_FAILED) {
        hw->gpio = NULL;
        set_error(error, error_size, "mmap gpio failed: %s", strerror(errno));
        goto fail;
    }
    if (!check_gpio_mux(hw->gpio, NULL, NULL, NULL)) {
        set_error(error, error_size, "gpio mux/direction mismatch");
        goto fail;
    }

    hw->shared = mmap(NULL, sizeof(*hw->shared), PROT_READ | PROT_WRITE,
                      MAP_SHARED | MAP_ANONYMOUS, -1, 0);
    if (hw->shared == MAP_FAILED) {
        hw->shared = NULL;
        set_error(error, error_size, "mmap guard state failed: %s", strerror(errno));
        goto fail;
    }
    memset(hw->shared, 0, sizeof(*hw->shared));

    g_sig_abort = 0;
    (void)signal(SIGTERM, on_term_signal);
    (void)signal(SIGINT, on_term_signal);
    (void)signal(SIGHUP, on_term_signal);
    (void)signal(SIGPIPE, SIG_IGN);
    hw->abort_flag = &g_sig_abort;

    hw->guard_pid = spawn_watchdog(hw);
    if (hw->guard_pid < 0) {
        set_error(error, error_size, "spawn watchdog failed: %s", strerror(errno));
        goto fail;
    }

    if (wait_kernel_quiet(hw) != 0) {
        set_error(error, error_size, "kernel epaper driver did not quiesce");
        goto fail;
    }

    hw->bus.ctx = hw;
    hw->bus.write = bus_write_cb;
    hw->bus.reset = bus_reset_cb;
    hw->bus.busy = bus_busy_cb;
    hw->bus.time_us = bus_time_us_cb;
    hw->bus.sleep_us = bus_sleep_us_cb;
    hw->bus.heartbeat = bus_heartbeat_cb;
    hw->bus.should_abort = bus_should_abort_cb;
    hw->bus.on_power_state = bus_power_state_cb;
    return hw;

fail:
    (void)c1_epd_hw_close(hw);
    return NULL;
}

const c1_epd_bus *c1_epd_hw_bus(c1_epd_hw *hw)
{
    return hw != NULL ? &hw->bus : NULL;
}

void c1_epd_hw_heartbeat(c1_epd_hw *hw)
{
    if (hw != NULL) send_hb(hw);
}

int c1_epd_hw_close(c1_epd_hw *hw)
{
    int guard_ok = 0;
    if (hw == NULL) return 0;

    if (hw->gpio != NULL && hw->shared != NULL && hw->shared->touched) {
        hw->restoring = 1;
        emergency_safe_sleep(hw);
    }

    if (hw->hb_fd >= 0) {
        (void)close(hw->hb_fd);
        hw->hb_fd = -1;
    }
    if (hw->guard_pid > 0) {
        int status = 0;
        while (waitpid(hw->guard_pid, &status, 0) < 0 && errno == EINTR) {
        }
        guard_ok = (WIFEXITED(status) && WEXITSTATUS(status) == 0) ? 0 : -1;
        hw->guard_pid = -1;
    }
    if (hw->shared != NULL) {
        (void)munmap(hw->shared, sizeof(*hw->shared));
        hw->shared = NULL;
    }
    if (hw->gpio != NULL) {
        (void)munmap((void *)(uintptr_t)hw->gpio, 4096U);
        hw->gpio = NULL;
    }
    if (hw->mem_fd >= 0) {
        (void)close(hw->mem_fd);
        hw->mem_fd = -1;
    }
    if (hw->owns_lease && hw->lease_fd >= 0) {
        c1_app_lease_release(hw->lease_fd);
        hw->lease_fd = -1;
    }
    free(hw);
    return guard_ok;
}

static uint32_t read_le32(const uint8_t *p)
{
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) |
           ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

int c1_epd_response_load(const char *path,
                         c1_epd_response_map *out,
                         char *error,
                         size_t error_size)
{
    struct stat st;
    int fd;
    void *mapped;
    const uint8_t *bytes;
    uint32_t version, payload_bytes;
    unsigned char actual_digest[C1_SHA256_SIZE];

    if (path == NULL || out == NULL) {
        set_error(error, error_size, "invalid response table argument");
        return -1;
    }
    memset(out, 0, sizeof(*out));

    fd = open(path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    if (fd < 0) {
        set_error(error, error_size, "open response table failed: %s", strerror(errno));
        return -1;
    }
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) ||
        (uint64_t)st.st_size != (uint64_t)C1_EPD_RESPONSE_FILE_BYTES) {
        set_error(error, error_size, "response table size or file type rejected");
        (void)close(fd);
        return -1;
    }

    mapped = mmap(NULL, C1_EPD_RESPONSE_FILE_BYTES, PROT_READ, MAP_PRIVATE, fd, 0);
    (void)close(fd);
    if (mapped == MAP_FAILED) {
        set_error(error, error_size, "mmap response table failed: %s", strerror(errno));
        return -1;
    }

    bytes = (const uint8_t *)mapped;
    version = read_le32(bytes + 8U);
    payload_bytes = read_le32(bytes + 12U);
    if (memcmp(bytes, C1_EPD_RESPONSE_MAGIC, 8U) != 0 ||
        version != 1U || payload_bytes != C1_EPD_RESPONSE_DATA_BYTES) {
        set_error(error, error_size, "response table header rejected");
        (void)munmap(mapped, C1_EPD_RESPONSE_FILE_BYTES);
        return -1;
    }

    c1_sha256(bytes + C1_EPD_RESPONSE_HEADER_BYTES, C1_EPD_RESPONSE_DATA_BYTES, actual_digest);
    if (memcmp(actual_digest, bytes + 16U, C1_SHA256_SIZE) != 0) {
        set_error(error, error_size, "response table sha256 mismatch");
        (void)munmap(mapped, C1_EPD_RESPONSE_FILE_BYTES);
        return -1;
    }

    out->map_base = mapped;
    out->map_len = C1_EPD_RESPONSE_FILE_BYTES;
    out->table = (const uint16_t *)(const void *)(bytes + C1_EPD_RESPONSE_HEADER_BYTES);
    out->locked = (mlock(mapped, C1_EPD_RESPONSE_FILE_BYTES) == 0);
    return 0;
}

void c1_epd_response_unload(c1_epd_response_map *map)
{
    if (map == NULL || map->map_base == NULL) return;
    if (map->locked) {
        (void)munlock(map->map_base, map->map_len);
    }
    (void)munmap(map->map_base, map->map_len);
    memset(map, 0, sizeof(*map));
}
