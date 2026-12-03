/* Standalone host regression for C1ancher epd session (FAST_BW) & kernel fallback.
 * Acts as both test runner and mock C1ancher binary (when argv[1] == "epd").
 * Compile with: -std=c11 -O2 -Wall -Wextra -Wpedantic -Werror -DCHICHU_HOST -DCCG_DISP_ENABLE_BACKEND -Isrc */
#include <assert.h>
#include <errno.h>
#include <fcntl.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

static char s_test_dev[256];
static char s_test_refresh[256];
static char s_test_refresh_max[256];
static char s_test_fast_only[256];

#define EPAPER_DEV s_test_dev
#define EPAPER_REFRESH s_test_refresh
#define EPAPER_REFRESH_MAX s_test_refresh_max
#define EPAPER_FAST_ONLY s_test_fast_only

#include "../src/platform/display.c"

static uint64_t s_mock_now_ms = 10000;
uint64_t now_ms(void) { return s_mock_now_ms; }
void sleep_until(uint64_t t_ms) {
    if (t_ms > s_mock_now_ms) s_mock_now_ms = t_ms;
}
void input_drain(void) {}

/* ---------------- Mock C1ancher child implementation ---------------- */

static void mock_log_line(const char *path, const char *line) {
    if (!path || !path[0]) return;
    int fd = open(path, O_WRONLY | O_CREAT | O_APPEND, 0600);
    if (fd >= 0) {
        size_t len = strlen(line);
        ssize_t w = write(fd, line, len);
        (void)w;
        close(fd);
    }
}

static bool mock_send_reply(int32_t status) {
    uint8_t rep[8];
    uint32_t u = (uint32_t)status;
    rep[0] = 'C';
    rep[1] = '1';
    rep[2] = 'R';
    rep[3] = '1';
    rep[4] = (uint8_t)(u & 0xffu);
    rep[5] = (uint8_t)((u >> 8) & 0xffu);
    rep[6] = (uint8_t)((u >> 16) & 0xffu);
    rep[7] = (uint8_t)((u >> 24) & 0xffu);
    return write_all(STDOUT_FILENO, rep, sizeof(rep));
}

static int run_mock_c1ancher(int argc, char **argv) {
    const char *log_path = getenv("MOCK_LOG_PATH");
    if (argc >= 3 && strcmp(argv[2], "probe") == 0) {
        mock_log_line(log_path, "PROBE\n");
        const char *mode = getenv("MOCK_PROBE_MODE");
        if (!mode || strcmp(mode, "ok") == 0) {
            const char *out = "C1EPD-PROBE 1 supported=1 profile=mock-host reason=ok\n";
            ssize_t w = write(STDOUT_FILENO, out, strlen(out));
            (void)w;
            return 0;
        }
        if (strcmp(mode, "bad_output") == 0) {
            const char *out = "unexpected-output\n";
            ssize_t w = write(STDOUT_FILENO, out, strlen(out));
            (void)w;
            return 0;
        }
        const char *out = "C1EPD-PROBE 1 supported=0 profile=none reason=unsupported\n";
        ssize_t w = write(STDOUT_FILENO, out, strlen(out));
        (void)w;
        return 1;
    }

    if (argc >= 3 && strcmp(argv[2], "session") == 0) {
        int lease_fd = -1;
        for (int i = 3; i + 1 < argc; i++) {
            if (strcmp(argv[i], "--lease-fd") == 0) {
                lease_fd = atoi(argv[i + 1]);
            }
        }
        if (lease_fd >= 0) {
            struct stat st;
            int fl = fcntl(lease_fd, F_GETFD);
            char line[128];
            if (fstat(lease_fd, &st) == 0 && fl >= 0) {
                snprintf(line, sizeof(line), "LEASE fd=%d ino=%llu cloexec=%d\n",
                         lease_fd, (unsigned long long)st.st_ino, (fl & FD_CLOEXEC) ? 1 : 0);
            } else {
                snprintf(line, sizeof(line), "LEASE fd=%d INVALID\n", lease_fd);
            }
            mock_log_line(log_path, line);
        } else {
            mock_log_line(log_path, "LEASE none\n");
        }

        const char *fail_mode = getenv("MOCK_FAIL_MODE");
        int fast_bw_count = 0;
        uint8_t payload[CCG_FRAME_BYTES];

        for (;;) {
            uint8_t hdr[16];
            if (!read_all(STDIN_FILENO, hdr, sizeof(hdr))) {
                mock_log_line(log_path, "EOF\n");
                return 0;
            }
            if (memcmp(hdr, "C1E1", 4) != 0) {
                mock_log_line(log_path, "BAD_MAGIC\n");
                return 2;
            }
            uint16_t op = (uint16_t)((uint16_t)hdr[4] | ((uint16_t)hdr[5] << 8));
            uint16_t flags = (uint16_t)((uint16_t)hdr[6] | ((uint16_t)hdr[7] << 8));
            uint32_t arg0 = (uint32_t)hdr[8] | ((uint32_t)hdr[9] << 8) |
                            ((uint32_t)hdr[10] << 16) | ((uint32_t)hdr[11] << 24);
            uint32_t plen = (uint32_t)hdr[12] | ((uint32_t)hdr[13] << 8) |
                            ((uint32_t)hdr[14] << 16) | ((uint32_t)hdr[15] << 24);

            if (plen > sizeof(payload)) {
                (void)mock_send_reply(-22);
                return 1;
            }
            if (plen > 0) {
                if (!read_all(STDIN_FILENO, payload, plen)) return 1;
            }

            if (op == C1_EPD_OP_PING) {
                mock_log_line(log_path, "PING\n");
                if (fail_mode && strcmp(fail_mode, "ping_fail") == 0) {
                    (void)mock_send_reply(-22);
                    return 0;
                }
                if (!mock_send_reply(0)) return 1;
            } else if (op == C1_EPD_OP_FAST_BW) {
                fast_bw_count++;
                char line[128];
                snprintf(line, sizeof(line), "FAST_BW flags=%u arg0=%u len=%u b0=%02x bN=%02x\n",
                         (unsigned)flags, (unsigned)arg0, (unsigned)plen,
                         plen > 0 ? (unsigned)payload[0] : 0u,
                         plen > 0 ? (unsigned)payload[plen - 1] : 0u);
                mock_log_line(log_path, line);
                if (plen != CCG_FRAME_BYTES) {
                    (void)mock_send_reply(-22);
                    continue;
                }
                if (fail_mode && strcmp(fail_mode, "error_on_2") == 0 && fast_bw_count == 2) {
                    (void)mock_send_reply(-5);
                    continue;
                }
                if (fail_mode && strcmp(fail_mode, "crash_on_2") == 0 && fast_bw_count == 2) {
                    _exit(1);
                }
                if (!mock_send_reply(0)) return 1;
            } else if (op == C1_EPD_OP_HANDOFF) {
                mock_log_line(log_path, "HANDOFF\n");
                (void)mock_send_reply(0);
                return 0;
            } else {
                (void)mock_send_reply(-89);
            }
        }
    }

    return 2;
}

/* ---------------- Test helpers ---------------- */

static void write_text_file(const char *path, const char *content) {
    int fd = open(path, O_WRONLY | O_CREAT | O_TRUNC, 0600);
    assert(fd >= 0);
    if (content && content[0] != '\0') {
        size_t len = strlen(content);
        assert(write(fd, content, len) == (ssize_t)len);
    }
    close(fd);
}

static size_t read_file_all(const char *path, char *buf, size_t cap) {
    int fd = open(path, O_RDONLY);
    if (fd < 0) {
        if (cap > 0) buf[0] = '\0';
        return 0;
    }
    size_t off = 0;
    while (off + 1 < cap) {
        ssize_t n = read(fd, buf + off, cap - 1 - off);
        if (n <= 0) break;
        off += (size_t)n;
    }
    buf[off] = '\0';
    close(fd);
    return off;
}

static size_t file_size_bytes(const char *path) {
    struct stat st;
    if (stat(path, &st) != 0) return 0;
    return (size_t)st.st_size;
}

static void reset_test_files(const char *log_path) {
    write_text_file(s_test_dev, "");
    write_text_file(s_test_refresh, "");
    write_text_file(s_test_fast_only, "");
    write_text_file(s_test_refresh_max, "30\n");
    write_text_file(log_path, "");
    s_fast_writes = 0;
    s_full_refreshes = 0;
    s_skips = 0;
    s_refresh_errors = 0;
    s_fast_since_full = 0;
    s_mock_now_ms = 10000;
}

static void assert_no_zombie(pid_t pid) {
    assert(pid > 0);
    int st = 0;
    pid_t r = waitpid(pid, &st, WNOHANG);
    assert(r == -1 && errno == ECHILD);
}

/* ---------------- Test scenarios ---------------- */

static void test_session_happy_path_and_lease(const char *tmpdir, const char *log_path) {
    reset_test_files(log_path);
    setenv("MOCK_PROBE_MODE", "ok", 1);
    unsetenv("MOCK_FAIL_MODE");
    unsetenv("C1_CHICHO_EPD_MODE");
    unsetenv("C1_CHICHU_EPD_MODE");

    /* Create lease file with FD_CLOEXEC set to prove display.c clears it on fd 3. */
    char lease_path[256];
    snprintf(lease_path, sizeof(lease_path), "%s/lease.lock", tmpdir);
    int lease_fd = open(lease_path, O_CREAT | O_RDWR | O_CLOEXEC, 0600);
    assert(lease_fd >= 0);
    struct stat lease_st;
    assert(fstat(lease_fd, &lease_st) == 0);

    char fd_str[32];
    snprintf(fd_str, sizeof(fd_str), "%d", lease_fd);
    setenv("C1_APP_LEASE_FD", fd_str, 1);

    assert(disp_init() == 0);
    assert(disp_using_epd_session());
    pid_t child_pid = s_sess_pid;
    assert(child_pid > 0);

    /* 1st frame via disp_fast() must send force_initial_white=1 */
    memset(g_fb, 0xAA, CCG_FRAME_BYTES);
    assert(disp_fast() == true);

    /* Identical frame must be deduplicated (no RPC) */
    assert(disp_fast() == false);

    /* 2nd distinct frame via disp_fast() must send force_initial_white=0 */
    memset(g_fb, 0x55, CCG_FRAME_BYTES);
    assert(disp_fast() == true);

    /* Full refresh request must send force_initial_white=1 */
    memset(g_fb, 0x33, CCG_FRAME_BYTES);
    disp_force_full();

    /* Identical frame right after full refresh must be deduplicated */
    assert(disp_fast() == false);

    /* Resume must force force_initial_white=1 */
    disp_resume();

    disp_stats_t st;
    disp_get_stats(&st);
    assert(st.fast_writes == 2);
    assert(st.full_refreshes == 2);
    assert(st.skips == 2);

    /* Shutdown must send HANDOFF and reap child */
    disp_cleanup();
    assert(!disp_using_epd_session());
    assert_no_zombie(child_pid);

    /* Parent lease fd must remain valid */
    struct stat lease_st2;
    assert(fstat(lease_fd, &lease_st2) == 0 && lease_st2.st_ino == lease_st.st_ino);
    close(lease_fd);
    unsetenv("C1_APP_LEASE_FD");
    unlink(lease_path);

    /* Kernel device must remain untouched during pure session run */
    assert(file_size_bytes(s_test_dev) == 0);

    char log_buf[4096];
    read_file_all(log_path, log_buf, sizeof(log_buf));
    char expected_lease[128];
    snprintf(expected_lease, sizeof(expected_lease),
             "LEASE fd=3 ino=%llu cloexec=0\n", (unsigned long long)lease_st.st_ino);
    assert(strstr(log_buf, "PROBE\n") != NULL);
    assert(strstr(log_buf, expected_lease) != NULL);
    assert(strstr(log_buf, "PING\n") != NULL);
    assert(strstr(log_buf, "FAST_BW flags=1 arg0=0 len=5624 b0=aa bN=aa\n") != NULL);
    assert(strstr(log_buf, "FAST_BW flags=0 arg0=0 len=5624 b0=55 bN=55\n") != NULL);
    assert(strstr(log_buf, "FAST_BW flags=1 arg0=0 len=5624 b0=33 bN=33\n") != NULL);
    assert(strstr(log_buf, "HANDOFF\n") != NULL);
    puts("ok: session happy path, lease fd=3 passthrough, dedup, force_initial_white, HANDOFF");
}

static void test_hot_fallback_on_error(const char *log_path, const char *fail_mode, const char *label) {
    reset_test_files(log_path);
    setenv("MOCK_PROBE_MODE", "ok", 1);
    setenv("MOCK_FAIL_MODE", fail_mode, 1);
    unsetenv("C1_APP_LEASE_FD");
    unsetenv("C1_CHICHO_EPD_MODE");
    unsetenv("C1_CHICHU_EPD_MODE");

    assert(disp_init() == 0);
    assert(disp_using_epd_session());
    pid_t child_pid = s_sess_pid;

    /* Frame 1 succeeds via session */
    memset(g_fb, 0x11, CCG_FRAME_BYTES);
    assert(disp_fast() == true);
    assert(disp_using_epd_session());
    assert(file_size_bytes(s_test_dev) == 0);

    /* Frame 2 triggers session failure -> hot fallback to kernel full refresh */
    memset(g_fb, 0x22, CCG_FRAME_BYTES);
    assert(disp_fast() == true);
    assert(!disp_using_epd_session());
    assert_no_zombie(child_pid);

    /* Verify kernel full refresh happened: fast_refresh_only=0, refresh=1, 5624 bytes of 0x22 */
    assert(file_size_bytes(s_test_dev) == CCG_FRAME_BYTES);
    uint8_t dev_buf[CCG_FRAME_BYTES * 2];
    int fd = open(s_test_dev, O_RDONLY);
    assert(fd >= 0);
    assert(read(fd, dev_buf, CCG_FRAME_BYTES) == (ssize_t)CCG_FRAME_BYTES);
    close(fd);
    assert(dev_buf[0] == 0x22 && dev_buf[CCG_FRAME_BYTES - 1] == 0x22);

    char sys_buf[32];
    read_file_all(s_test_refresh, sys_buf, sizeof(sys_buf));
    assert(strcmp(sys_buf, "1") == 0);
    read_file_all(s_test_fast_only, sys_buf, sizeof(sys_buf));
    assert(strcmp(sys_buf, "0") == 0);

    /* Advance clock > 1.5s and send Frame 3 on kernel path (should set fast_refresh_only=1) */
    s_mock_now_ms += 2000;
    memset(g_fb, 0x44, CCG_FRAME_BYTES);
    assert(disp_fast() == true);
    assert(file_size_bytes(s_test_dev) == CCG_FRAME_BYTES * 2);
    read_file_all(s_test_fast_only, sys_buf, sizeof(sys_buf));
    assert(strcmp(sys_buf, "1") == 0);

    /* Cleanup must restore fast_refresh_only=0 */
    disp_cleanup();
    read_file_all(s_test_fast_only, sys_buf, sizeof(sys_buf));
    assert(strcmp(sys_buf, "0") == 0);
    printf("ok: hot fallback (%s)\n", label);
}

static void test_startup_fallbacks(const char *log_path) {
    char sys_buf[32];

    /* 1) Old core: probe returns unsupported */
    reset_test_files(log_path);
    setenv("MOCK_PROBE_MODE", "unsupported", 1);
    unsetenv("MOCK_FAIL_MODE");
    unsetenv("C1_CHICHO_EPD_MODE");
    unsetenv("C1_CHICHU_EPD_MODE");

    assert(disp_init() == 0);
    assert(!disp_using_epd_session());
    memset(g_fb, 0x77, CCG_FRAME_BYTES);
    disp_force_full();
    assert(disp_fast() == false); /* deduplicated */
    assert(file_size_bytes(s_test_dev) == CCG_FRAME_BYTES);
    disp_cleanup();
    read_file_all(s_test_fast_only, sys_buf, sizeof(sys_buf));
    assert(strcmp(sys_buf, "0") == 0);
    puts("ok: old-core probe unsupported automatic fallback");

    /* 2) PING failure during startup */
    reset_test_files(log_path);
    setenv("MOCK_PROBE_MODE", "ok", 1);
    setenv("MOCK_FAIL_MODE", "ping_fail", 1);
    assert(disp_init() == 0);
    assert(!disp_using_epd_session());
    disp_cleanup();
    puts("ok: PING handshake failure automatic fallback");

    /* 3) C1_CHICHO_EPD_MODE=kernel skips probe completely */
    reset_test_files(log_path);
    setenv("MOCK_PROBE_MODE", "ok", 1);
    unsetenv("MOCK_FAIL_MODE");
    setenv("C1_CHICHO_EPD_MODE", "kernel", 1);
    assert(disp_init() == 0);
    assert(!disp_using_epd_session());
    char log_buf[256];
    read_file_all(log_path, log_buf, sizeof(log_buf));
    assert(log_buf[0] == '\0');
    disp_cleanup();
    unsetenv("C1_CHICHO_EPD_MODE");
    puts("ok: C1_CHICHO_EPD_MODE=kernel override skips probe");

    /* 4) C1_CHICHU_EPD_MODE=kernel also skips probe */
    reset_test_files(log_path);
    setenv("C1_CHICHU_EPD_MODE", "kernel", 1);
    assert(disp_init() == 0);
    assert(!disp_using_epd_session());
    read_file_all(log_path, log_buf, sizeof(log_buf));
    assert(log_buf[0] == '\0');
    disp_cleanup();
    unsetenv("C1_CHICHU_EPD_MODE");
    puts("ok: C1_CHICHU_EPD_MODE=kernel override skips probe");
}

int main(int argc, char **argv) {
    if (argc >= 2 && strcmp(argv[1], "epd") == 0) {
        return run_mock_c1ancher(argc, argv);
    }

    char self_path[512];
    ssize_t slen = readlink("/proc/self/exe", self_path, sizeof(self_path) - 1);
    assert(slen > 0);
    self_path[slen] = '\0';
    setenv("C1_EPD_BIN", self_path, 1);

    char tmpl[] = "/tmp/ccg-disp-test-XXXXXX";
    char *tmpdir = mkdtemp(tmpl);
    assert(tmpdir != NULL);

    char log_path[256];
    snprintf(s_test_dev, sizeof(s_test_dev), "%s/epaper_lcd", tmpdir);
    snprintf(s_test_refresh, sizeof(s_test_refresh), "%s/refresh", tmpdir);
    snprintf(s_test_refresh_max, sizeof(s_test_refresh_max), "%s/refresh_max", tmpdir);
    snprintf(s_test_fast_only, sizeof(s_test_fast_only), "%s/fast_refresh_only", tmpdir);
    snprintf(log_path, sizeof(log_path), "%s/mock.log", tmpdir);
    setenv("MOCK_LOG_PATH", log_path, 1);

    test_session_happy_path_and_lease(tmpdir, log_path);
    test_hot_fallback_on_error(log_path, "error_on_2", "status=-EIO");
    test_hot_fallback_on_error(log_path, "crash_on_2", "broken-pipe/EOF");
    test_startup_fallbacks(log_path);

    unlink(s_test_dev);
    unlink(s_test_refresh);
    unlink(s_test_refresh_max);
    unlink(s_test_fast_only);
    unlink(log_path);
    rmdir(tmpdir);

    puts("PASS: display epd session and kernel fallback");
    return 0;
}
