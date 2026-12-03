#include "display.h"
#include "time.h"
#include "input.h"
#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#ifndef EPAPER_DEV
#define EPAPER_DEV "/dev/epaper_lcd"
#endif
#ifndef EPAPER_REFRESH
#define EPAPER_REFRESH "/sys/devices/platform/e0266a128/epaper/refresh"
#endif
#ifndef EPAPER_REFRESH_MAX
#define EPAPER_REFRESH_MAX "/sys/devices/platform/e0266a128/epaper/refresh_max"
#endif
#ifndef EPAPER_FAST_ONLY
#define EPAPER_FAST_ONLY "/sys/devices/platform/e0266a128/epaper/fast_refresh_only"
#endif
#ifndef C1_EPD_BIN_DEFAULT
#define C1_EPD_BIN_DEFAULT "/usr/data/c1/bin/C1ancher"
#endif

enum {
    C1_EPD_OP_STATIC_GRAY32 = 1,
    C1_EPD_OP_FAST_BW       = 2,
    C1_EPD_OP_DYN_BEGIN     = 3,
    C1_EPD_OP_DYN_FRAME     = 4,
    C1_EPD_OP_DYN_END       = 5,
    C1_EPD_OP_PING          = 6,
    C1_EPD_OP_HANDOFF       = 7
};

#define C1_EPD_FAST_BW_FORCE_WHITE 0x0001u
#define C1_EPD_SESSION_FULL_GAP_MS 250u

uint8_t g_fb[CCG_FRAME_BYTES];

static uint8_t s_last[CCG_FRAME_BYTES];
static bool s_has_last = false;

#if !defined(CHICHU_HOST) || defined(CCG_DISP_ENABLE_BACKEND)
typedef enum {
    DISP_BACKEND_NONE = 0,
    DISP_BACKEND_SESSION = 1,
    DISP_BACKEND_KERNEL = 2
} disp_backend_t;

static disp_backend_t s_backend = DISP_BACKEND_NONE;

/* C1ancher epd session 状态 */
static pid_t s_sess_pid = -1;
static int s_sess_in = -1;      /* 父写子 stdin */
static int s_sess_out = -1;     /* 父读子 stdout */
static bool s_sess_primed = false;

/* 内核 /dev/epaper_lcd 状态 */
static int s_fd = -1;
static bool s_kernel_used = false;
static bool s_kernel_fast_only = false;
#endif

static uint64_t s_last_full_ms = 0;
static uint32_t s_full_gap_ms = CCG_FULL_GAP_MIN_MS;
static bool s_pending_full = false;

static bool s_auto_full_enabled = false;   /* 实测快刷干净, 默认关闭防残影插刷 */

static uint64_t s_last_write_us = 0;   /* 最近一次写帧耗时(面板忙等待) */
static uint32_t s_max_write_us = 0;
static uint64_t s_sum_write_us = 0;
static uint32_t s_write_count = 0;

static uint32_t s_fast_writes = 0;
static uint32_t s_full_refreshes = 0;
static uint32_t s_skips = 0;
static uint32_t s_refresh_errors = 0;
static uint32_t s_fast_since_full = 0;

#if !defined(CHICHU_HOST) || defined(CCG_DISP_ENABLE_BACKEND)

static void sleep_ms_short(long ms) {
    struct timespec ts;
    ts.tv_sec = ms / 1000L;
    ts.tv_nsec = (ms % 1000L) * 1000000L;
    (void)nanosleep(&ts, NULL);
}

static void ensure_sigpipe_ignored(void) {
    struct sigaction old_act;
    if (sigaction(SIGPIPE, NULL, &old_act) == 0 && old_act.sa_handler == SIG_DFL) {
        struct sigaction ign;
        memset(&ign, 0, sizeof(ign));
        ign.sa_handler = SIG_IGN;
        (void)sigaction(SIGPIPE, &ign, NULL);
    }
}

static bool write_all(int fd, const uint8_t *buf, size_t len) {
    size_t off = 0;
    while (off < len) {
        ssize_t n = write(fd, buf + off, len - off);
        if (n > 0) {
            off += (size_t)n;
        } else if (n < 0 && errno == EINTR) {
            continue;
        } else {
            return false;
        }
    }
    return true;
}

static bool read_all(int fd, uint8_t *buf, size_t len) {
    size_t off = 0;
    while (off < len) {
        ssize_t n = read(fd, buf + off, len - off);
        if (n > 0) {
            off += (size_t)n;
        } else if (n < 0 && errno == EINTR) {
            continue;
        } else {
            return false;
        }
    }
    return true;
}

static bool write_sysfs_digit(const char *path, char digit) {
    int fd = open(path, O_WRONLY | O_CLOEXEC);
    if (fd < 0) return false;
    ssize_t n = write(fd, &digit, 1);
    close(fd);
    return n == 1;
}

static int read_refresh_max(void) {
    char buf[16];
    int fd = open(EPAPER_REFRESH_MAX, O_RDONLY | O_CLOEXEC);
    if (fd < 0) return CCG_REFRESH_MAX_DEFAULT;
    ssize_t n = read(fd, buf, sizeof(buf) - 1);
    close(fd);
    if (n <= 0) return CCG_REFRESH_MAX_DEFAULT;
    buf[n] = 0;
    int v = 0;
    for (ssize_t i = 0; i < n && buf[i] >= '0' && buf[i] <= '9'; i++)
        v = v * 10 + (buf[i] - '0');
    if (v < 10) return CCG_REFRESH_MAX_DEFAULT;  /* 异常值兜底 */
    return v;
}

static const char *resolve_epd_bin(void) {
    const char *env = getenv("C1_EPD_BIN");
    if (env && env[0] != '\0') return env;
    return C1_EPD_BIN_DEFAULT;
}

static bool want_kernel_only(void) {
    const char *mode = getenv("C1_CHICHO_EPD_MODE");
    if (mode && strcmp(mode, "kernel") == 0) return true;
    mode = getenv("C1_CHICHU_EPD_MODE");
    if (mode && strcmp(mode, "kernel") == 0) return true;
    return false;
}

static int dup_inherited_lease_fd(void) {
    const char *raw = getenv("C1_APP_LEASE_FD");
    if (!raw || raw[0] == '\0') return -1;
    char *end = NULL;
    errno = 0;
    long v = strtol(raw, &end, 10);
    if (errno != 0 || end == raw || *end != '\0' || v < 0 || v > 65535) {
        return -1;
    }
    return dup((int)v);
}

static int move_fd_above_3(int fd) {
    if (fd < 0 || fd > 3) return fd;
    int nfd = fcntl(fd, F_DUPFD, 4);
    if (nfd >= 0) {
        close(fd);
        return nfd;
    }
    return fd;
}

static bool epd_probe(const char *bin) {
    if (!bin || bin[0] == '\0') return false;
    if (access(bin, X_OK) != 0) return false;

    int out_pipe[2];
    if (pipe(out_pipe) != 0) return false;

    pid_t pid = fork();
    if (pid < 0) {
        close(out_pipe[0]);
        close(out_pipe[1]);
        return false;
    }
    if (pid == 0) {
        close(out_pipe[0]);
        if (out_pipe[1] != STDOUT_FILENO) {
            (void)dup2(out_pipe[1], STDOUT_FILENO);
            close(out_pipe[1]);
        }
        int devnull = open("/dev/null", O_RDWR);
        if (devnull >= 0) {
            if (devnull != STDIN_FILENO) (void)dup2(devnull, STDIN_FILENO);
            if (devnull != STDERR_FILENO) (void)dup2(devnull, STDERR_FILENO);
            if (devnull != STDIN_FILENO && devnull != STDERR_FILENO) close(devnull);
        }
        execl(bin, bin, "epd", "probe", (char *)NULL);
        _exit(127);
    }

    close(out_pipe[1]);
    char buf[256];
    size_t off = 0;
    while (off + 1 < sizeof(buf)) {
        ssize_t n = read(out_pipe[0], buf + off, sizeof(buf) - 1 - off);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) break;
        off += (size_t)n;
    }
    buf[off] = '\0';
    close(out_pipe[0]);

    int status = 0;
    pid_t wr;
    do {
        wr = waitpid(pid, &status, 0);
    } while (wr < 0 && errno == EINTR);
    if (wr != pid) return false;
    if (!WIFEXITED(status) || WEXITSTATUS(status) != 0) return false;
    return strstr(buf, "C1EPD-PROBE") != NULL && strstr(buf, "supported=1") != NULL;
}

static bool epd_session_rpc(uint16_t op, uint16_t flags, uint32_t arg0,
                            const uint8_t *payload, uint32_t payload_len) {
    if (s_sess_in < 0 || s_sess_out < 0) return false;
    uint8_t hdr[16];
    hdr[0] = 'C';
    hdr[1] = '1';
    hdr[2] = 'E';
    hdr[3] = '1';
    hdr[4] = (uint8_t)(op & 0xffu);
    hdr[5] = (uint8_t)((op >> 8) & 0xffu);
    hdr[6] = (uint8_t)(flags & 0xffu);
    hdr[7] = (uint8_t)((flags >> 8) & 0xffu);
    hdr[8] = (uint8_t)(arg0 & 0xffu);
    hdr[9] = (uint8_t)((arg0 >> 8) & 0xffu);
    hdr[10] = (uint8_t)((arg0 >> 16) & 0xffu);
    hdr[11] = (uint8_t)((arg0 >> 24) & 0xffu);
    hdr[12] = (uint8_t)(payload_len & 0xffu);
    hdr[13] = (uint8_t)((payload_len >> 8) & 0xffu);
    hdr[14] = (uint8_t)((payload_len >> 16) & 0xffu);
    hdr[15] = (uint8_t)((payload_len >> 24) & 0xffu);

    if (!write_all(s_sess_in, hdr, sizeof(hdr))) return false;
    if (payload_len > 0 && payload != NULL) {
        if (!write_all(s_sess_in, payload, payload_len)) return false;
    }

    uint8_t rep[8];
    if (!read_all(s_sess_out, rep, sizeof(rep))) return false;
    if (memcmp(rep, "C1R1", 4) != 0) return false;
    uint32_t raw_status = (uint32_t)rep[4] |
                          ((uint32_t)rep[5] << 8) |
                          ((uint32_t)rep[6] << 16) |
                          ((uint32_t)rep[7] << 24);
    return raw_status == 0u;
}

static void epd_session_close(bool send_handoff) {
    if (send_handoff && s_sess_pid > 0 && s_sess_in >= 0 && s_sess_out >= 0) {
        (void)epd_session_rpc(C1_EPD_OP_HANDOFF, 0u, 0u, NULL, 0u);
    }
    if (s_sess_in >= 0) {
        close(s_sess_in);
        s_sess_in = -1;
    }
    if (s_sess_out >= 0) {
        close(s_sess_out);
        s_sess_out = -1;
    }
    if (s_sess_pid > 0) {
        int status = 0;
        bool reaped = false;
        for (int i = 0; i < 50; i++) {
            pid_t wr = waitpid(s_sess_pid, &status, WNOHANG);
            if (wr == s_sess_pid || (wr < 0 && errno == ECHILD)) {
                reaped = true;
                break;
            }
            sleep_ms_short(10);
        }
        if (!reaped) {
            (void)kill(s_sess_pid, SIGTERM);
            for (int i = 0; i < 30; i++) {
                pid_t wr = waitpid(s_sess_pid, &status, WNOHANG);
                if (wr == s_sess_pid || (wr < 0 && errno == ECHILD)) {
                    reaped = true;
                    break;
                }
                sleep_ms_short(10);
            }
        }
        if (!reaped) {
            (void)kill(s_sess_pid, SIGKILL);
            pid_t wr;
            do {
                wr = waitpid(s_sess_pid, &status, 0);
            } while (wr < 0 && errno == EINTR);
        }
        s_sess_pid = -1;
    }
    s_sess_primed = false;
    if (s_backend == DISP_BACKEND_SESSION) {
        s_backend = DISP_BACKEND_NONE;
    }
}

static bool epd_session_open(const char *bin) {
    ensure_sigpipe_ignored();

    int in_pipe[2];
    int out_pipe[2];
    if (pipe(in_pipe) != 0) return false;
    if (pipe(out_pipe) != 0) {
        close(in_pipe[0]);
        close(in_pipe[1]);
        return false;
    }

    int dup_lease = dup_inherited_lease_fd();

    pid_t pid = fork();
    if (pid < 0) {
        close(in_pipe[0]);
        close(in_pipe[1]);
        close(out_pipe[0]);
        close(out_pipe[1]);
        if (dup_lease >= 0) close(dup_lease);
        return false;
    }
    if (pid == 0) {
        close(in_pipe[1]);
        close(out_pipe[0]);

        int child_in = move_fd_above_3(in_pipe[0]);
        int child_out = move_fd_above_3(out_pipe[1]);
        int child_lease = move_fd_above_3(dup_lease);

        if (dup2(child_in, STDIN_FILENO) < 0) _exit(127);
        close(child_in);
        if (dup2(child_out, STDOUT_FILENO) < 0) _exit(127);
        close(child_out);

        int devnull = open("/dev/null", O_WRONLY);
        if (devnull >= 0) {
            if (devnull != STDERR_FILENO) {
                (void)dup2(devnull, STDERR_FILENO);
                close(devnull);
            }
        }

        if (child_lease >= 0) {
            if (dup2(child_lease, 3) < 0) _exit(127);
            close(child_lease);
            int fl = fcntl(3, F_GETFD);
            if (fl >= 0) (void)fcntl(3, F_SETFD, fl & ~FD_CLOEXEC);
            execl(bin, bin, "epd", "session", "--lease-fd", "3", (char *)NULL);
        } else {
            execl(bin, bin, "epd", "session", (char *)NULL);
        }
        _exit(127);
    }

    close(in_pipe[0]);
    close(out_pipe[1]);
    if (dup_lease >= 0) close(dup_lease);

    (void)fcntl(in_pipe[1], F_SETFD, FD_CLOEXEC);
    (void)fcntl(out_pipe[0], F_SETFD, FD_CLOEXEC);

    s_sess_pid = pid;
    s_sess_in = in_pipe[1];
    s_sess_out = out_pipe[0];
    s_sess_primed = false;

    if (!epd_session_rpc(C1_EPD_OP_PING, 0u, 0u, NULL, 0u)) {
        epd_session_close(false);
        return false;
    }
    return true;
}

static bool kernel_open(void) {
    if (s_fd >= 0) {
        s_backend = DISP_BACKEND_KERNEL;
        return true;
    }
    s_fd = open(EPAPER_DEV, O_WRONLY | O_NONBLOCK | O_CLOEXEC);
    if (s_fd < 0) return false;
    s_kernel_used = true;
    s_kernel_fast_only = false;
    (void)write_sysfs_digit(EPAPER_FAST_ONLY, '0');

    int max = read_refresh_max();
    uint32_t gap = 60000u / (uint32_t)max;  /* 上限换算硬间隔 */
    if (gap < CCG_FULL_GAP_MIN_MS) gap = CCG_FULL_GAP_MIN_MS;
    if (gap > 10000u) gap = 10000u;
    s_full_gap_ms = gap;
    s_backend = DISP_BACKEND_KERNEL;
    return true;
}

static bool kernel_write_frame(bool full) {
    if (s_fd < 0) return false;
    if (full) {
        /* 严格遵循内核全刷顺序: fast_refresh_only=0 -> refresh=1 -> 写帧,
         * 切勿在写帧后立即改回 fast_refresh_only=1 打断异步全刷工作队列 */
        (void)write_sysfs_digit(EPAPER_FAST_ONLY, '0');
        s_kernel_fast_only = false;
        if (!write_sysfs_digit(EPAPER_REFRESH, '1')) {
            s_refresh_errors++;
        }
    } else if (!s_kernel_fast_only) {
        uint64_t now = now_ms();
        if (s_last_full_ms == 0 || (now >= s_last_full_ms && (now - s_last_full_ms) >= 1500u)) {
            if (write_sysfs_digit(EPAPER_FAST_ONLY, '1')) {
                s_kernel_fast_only = true;
            }
        }
    }

    ssize_t n = write(s_fd, g_fb, CCG_FRAME_BYTES);
    if (n != (ssize_t)CCG_FRAME_BYTES) {
        n = write(s_fd, g_fb, CCG_FRAME_BYTES);  /* 重试一次 */
        if (n != (ssize_t)CCG_FRAME_BYTES) return false;
    }
    return true;
}

#endif /* !CHICHU_HOST || CCG_DISP_ENABLE_BACKEND */

int disp_init(void) {
#if defined(CHICHU_HOST) && !defined(CCG_DISP_ENABLE_BACKEND)
    memset(s_last, 0, sizeof(s_last));
    s_has_last = false;
    return 0;
#else
    disp_cleanup();
    memset(s_last, 0, sizeof(s_last));
    s_has_last = false;
    s_pending_full = false;
    s_last_full_ms = 0;
    s_fast_since_full = 0;

    if (!want_kernel_only()) {
        const char *bin = resolve_epd_bin();
        if (epd_probe(bin) && epd_session_open(bin)) {
            s_backend = DISP_BACKEND_SESSION;
            s_sess_primed = false;
            s_full_gap_ms = C1_EPD_SESSION_FULL_GAP_MS;
            return 0;
        }
    }

    if (kernel_open()) {
        return 0;
    }
    return -1;
#endif
}

void disp_cleanup(void) {
#if !defined(CHICHU_HOST) || defined(CCG_DISP_ENABLE_BACKEND)
    if (s_backend == DISP_BACKEND_SESSION || s_sess_pid > 0) {
        epd_session_close(true);
    }
    if (s_fd >= 0) {
        close(s_fd);
        s_fd = -1;
    }
    if (s_kernel_used) {
        (void)write_sysfs_digit(EPAPER_FAST_ONLY, '0');
        s_kernel_used = false;
        s_kernel_fast_only = false;
    }
    s_backend = DISP_BACKEND_NONE;
#endif
}

bool disp_using_epd_session(void) {
#if defined(CHICHU_HOST) && !defined(CCG_DISP_ENABLE_BACKEND)
    return false;
#else
    return s_backend == DISP_BACKEND_SESSION && s_sess_pid > 0;
#endif
}

/* 写帧 + 可选全刷; 返回是否成功写屏, out_did_full 标识是否发生热回退内核全刷 */
static bool write_frame(bool full, bool *out_did_full) {
    if (out_did_full) *out_did_full = false;
#if defined(CHICHU_HOST) && !defined(CCG_DISP_ENABLE_BACKEND)
    (void)full;
    return false;  /* host 模式不写屏 */
#else
    struct timespec tw0, tw1;
    clock_gettime(CLOCK_MONOTONIC, &tw0);

    bool ok = false;
    if (s_backend == DISP_BACKEND_SESSION) {
        uint16_t flags = (full || !s_sess_primed) ? C1_EPD_FAST_BW_FORCE_WHITE : 0u;
        if (epd_session_rpc(C1_EPD_OP_FAST_BW, flags, 0u, g_fb, CCG_FRAME_BYTES)) {
            s_sess_primed = true;
            ok = true;
        } else {
            /* 会话异常/返回错误: 安全关闭会话并自动热回退到内核全刷一次继续运行 */
            epd_session_close(false);
            if (kernel_open()) {
                ok = kernel_write_frame(true);
                if (ok) {
                    s_last_full_ms = now_ms();
                    if (out_did_full) *out_did_full = true;
                }
            }
        }
    } else if (s_backend == DISP_BACKEND_KERNEL) {
        ok = kernel_write_frame(full);
    }

    if (ok) {
        clock_gettime(CLOCK_MONOTONIC, &tw1);
        s_last_write_us = (uint64_t)(tw1.tv_sec - tw0.tv_sec) * 1000000u +
                          (uint64_t)(tw1.tv_nsec - tw0.tv_nsec) / 1000u;
        if (s_last_write_us > s_max_write_us) s_max_write_us = (uint32_t)s_last_write_us;
        s_sum_write_us += s_last_write_us;
        s_write_count++;
    }
    return ok;
#endif
}

static void drain_input_twice(void) {
    input_drain();
    input_drain();
}

bool disp_fast(void) {
    if (!s_has_last || memcmp(g_fb, s_last, CCG_FRAME_BYTES) != 0) {
        memcpy(s_last, g_fb, CCG_FRAME_BYTES);
        s_has_last = true;
        bool did_full = false;
        bool ok = write_frame(false, &did_full);
        if (ok && did_full) {
            s_full_refreshes++;
            s_fast_since_full = 0;
        } else {
            if (ok) s_fast_writes++;
            s_fast_since_full++;
        }
        return true;
    }
    s_skips++;
    return false;
}

static void do_full(void) {
    drain_input_twice();
#ifdef CCG_TIMELINE
    extern void tm_mark(const char *);
    tm_mark("FULLstart");
#endif
    bool ok = write_frame(true, NULL);
#ifdef CCG_TIMELINE
    tm_mark("FULLend");
#endif
    if (ok) {
        memcpy(s_last, g_fb, CCG_FRAME_BYTES);
        s_has_last = true;
        s_full_refreshes++;
        s_fast_since_full = 0;
    }
    s_last_full_ms = now_ms();
    s_pending_full = false;
    drain_input_twice();
}

void disp_full(void) {
    uint64_t now = now_ms();
    if (now - s_last_full_ms < s_full_gap_ms) {
        s_pending_full = true;   /* 预算内延后 */
        return;
    }
    do_full();
}

void disp_force_full(void) {
    drain_input_twice();
    do_full();
}

void disp_blank(void) {
    memset(g_fb, 0xff, CCG_FRAME_BYTES);
    disp_force_full();
}

void disp_drain_pending(void) {
    if (!s_pending_full) return;
    uint64_t now = now_ms();
    uint64_t due = s_last_full_ms + s_full_gap_ms;
    if (now < due) {
        sleep_until(due);       /* 等到预算允许 */
    }
    do_full();
}

void disp_maybe_auto_full(void) {
    if (!s_auto_full_enabled) return;
    if (s_fast_since_full >= CCG_AUTO_FULL_FAST_MIN) {
        uint64_t now = now_ms();
        if (now - s_last_full_ms >= CCG_AUTO_FULL_GAP_MS) {
            do_full();
        }
    }
}

void disp_set_auto_full(bool on) { s_auto_full_enabled = on; }

void disp_suspend(void) { s_pending_full = false; }

void disp_resume(void) {
    s_has_last = false;         /* 强制下次全刷 */
#if !defined(CHICHU_HOST) || defined(CCG_DISP_ENABLE_BACKEND)
    s_sess_primed = false;      /* 会话下强制 force_initial_white=1 */
#endif
    s_last_full_ms = 0;         /* 重置预算(休眠时间不算) */
    disp_force_full();
}

bool disp_refresh_available(void) {
    return (now_ms() - s_last_full_ms) >= s_full_gap_ms;
}

bool disp_full_pending(void) { return s_pending_full; }

void disp_get_stats(disp_stats_t *out) {
    out->fast_writes = s_fast_writes;
    out->full_refreshes = s_full_refreshes;
    out->skips = s_skips;
    out->refresh_errors = s_refresh_errors;
    uint64_t now = now_ms();
    out->last_full_age_ms = (uint32_t)(now - s_last_full_ms);
    out->fast_since_full = s_fast_since_full;
}

uint32_t disp_last_write_us(void) { return (uint32_t)s_last_write_us; }
uint32_t disp_max_write_us(void) { return s_max_write_us; }
uint32_t disp_avg_write_us(void) {
    return s_write_count ? (uint32_t)(s_sum_write_us / s_write_count) : 0;
}
