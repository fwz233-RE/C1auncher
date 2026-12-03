#include "display/frame.h"
#include "platform/app_lease.h"

#include <assert.h>
#include <errno.h>
#include <fcntl.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

enum {
    TEST_FD_DEVICE = 100,
    TEST_FD_REFRESH = 101,
    TEST_FD_FAST_ONLY = 102
};

struct test_op {
    int fd;
    char path[128];
    uint8_t first_byte;
    size_t len;
};

static struct test_op g_ops[32];
static size_t g_op_count;
static int g_lease_mode; /* 0 = ok, 1 = wouldblock */
static int g_fail_refresh_errno;
static int g_fail_fast_only_errno;

static int test_open(const char *path, int flags, ...)
{
    (void)flags;
    if (strcmp(path, "/dev/epaper_lcd") == 0) {
        return TEST_FD_DEVICE;
    }
    if (strcmp(path, "/sys/devices/platform/e0266a128/epaper/refresh") == 0) {
        if (g_fail_refresh_errno != 0) {
            errno = g_fail_refresh_errno;
            return -1;
        }
        return TEST_FD_REFRESH;
    }
    if (strcmp(path, "/sys/devices/platform/e0266a128/epaper/fast_refresh_only") == 0) {
        if (g_fail_fast_only_errno != 0) {
            errno = g_fail_fast_only_errno;
            return -1;
        }
        return TEST_FD_FAST_ONLY;
    }
    errno = ENOENT;
    return -1;
}

static ssize_t test_write(int fd, const void *buf, size_t count)
{
    assert(g_op_count < sizeof(g_ops) / sizeof(g_ops[0]));
    g_ops[g_op_count].fd = fd;
    g_ops[g_op_count].len = count;
    g_ops[g_op_count].first_byte = count > 0U ? ((const uint8_t *)buf)[0] : 0U;
    if (fd == TEST_FD_DEVICE) {
        (void)snprintf(g_ops[g_op_count].path, sizeof(g_ops[g_op_count].path), "device");
    } else if (fd == TEST_FD_REFRESH) {
        (void)snprintf(g_ops[g_op_count].path, sizeof(g_ops[g_op_count].path), "refresh");
    } else if (fd == TEST_FD_FAST_ONLY) {
        (void)snprintf(g_ops[g_op_count].path, sizeof(g_ops[g_op_count].path), "fast_refresh_only");
    } else {
        errno = EBADF;
        return -1;
    }
    ++g_op_count;
    return (ssize_t)count;
}

static int test_close(int fd)
{
    (void)fd;
    return 0;
}

int c1_app_lease_guard_acquire(void)
{
    if (g_lease_mode == 1) {
        errno = EWOULDBLOCK;
        return -1;
    }
    return 55;
}

void c1_app_lease_release(int descriptor)
{
    assert(descriptor == 55);
}

#define open test_open
#define write test_write
#define close test_close
#include "../src/hal/linux/display.c"
#undef open
#undef write
#undef close

static c1_status sink_noop(void *context, const c1_record *record)
{
    (void)context;
    (void)record;
    return C1_STATUS_OK;
}

static void reset_test_state(void)
{
    g_op_count = 0U;
    g_lease_mode = 0;
    g_fail_refresh_errno = 0;
    g_fail_fast_only_errno = 0;
    c1_linux_display_reset_cache();
}

int main(void)
{
    uint8_t frame_a[C1_DISPLAY_FRAME_BYTES];
    uint8_t frame_b[C1_DISPLAY_FRAME_BYTES];
    c1_record_sink sink = {sink_noop, NULL};
    c1_linux_display_stats stats;

    memset(frame_a, 0xaa, sizeof(frame_a));
    memset(frame_b, 0x55, sizeof(frame_b));

    /* 1. Full refresh MUST clear fast_refresh_only=0 and arm refresh=1 BEFORE writing frame. */
    reset_test_state();
    assert(c1_linux_display_write_frame(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_OK);
    assert(g_op_count == 3U);
    assert(strcmp(g_ops[0].path, "fast_refresh_only") == 0);
    assert(g_ops[0].len == 1U && g_ops[0].first_byte == '0');
    assert(strcmp(g_ops[1].path, "refresh") == 0);
    assert(g_ops[1].len == 1U && g_ops[1].first_byte == '1');
    assert(strcmp(g_ops[2].path, "device") == 0);
    assert(g_ops[2].len == C1_DISPLAY_FRAME_BYTES && g_ops[2].first_byte == 0xaa);

    /* 2. Fast write with identical frame is skipped by cache. */
    g_op_count = 0U;
    assert(c1_linux_display_write_frame_fast(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_OK);
    assert(g_op_count == 0U);

    /* 3. Fast write with changed frame writes only device, never sysfs. */
    g_op_count = 0U;
    assert(c1_linux_display_write_frame_fast(NULL, frame_b, sizeof(frame_b), sink) == C1_STATUS_OK);
    assert(g_op_count == 1U);
    assert(strcmp(g_ops[0].path, "device") == 0);
    assert(g_ops[0].first_byte == 0x55);

    /* 4. Lease contention skips all sysfs and device I/O. */
    g_op_count = 0U;
    g_lease_mode = 1;
    assert(c1_linux_display_write_frame(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_OK);
    assert(g_op_count == 0U);

    /* 5. Missing fast_refresh_only (ENOENT) still arms refresh=1 and succeeds. */
    reset_test_state();
    g_fail_fast_only_errno = ENOENT;
    assert(c1_linux_display_write_frame(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_OK);
    assert(g_op_count == 2U);
    assert(strcmp(g_ops[0].path, "refresh") == 0);
    assert(strcmp(g_ops[1].path, "device") == 0);

    /* 6. Refresh failure still writes the frame but reports IO_ERROR. */
    reset_test_state();
    g_fail_refresh_errno = EACCES;
    assert(c1_linux_display_write_frame(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_IO_ERROR);
    assert(g_op_count == 2U);
    assert(strcmp(g_ops[0].path, "fast_refresh_only") == 0);
    assert(strcmp(g_ops[1].path, "device") == 0);

    /* 7. Invalidate cache (after gray32 lock) forces next fast write to upgrade to full refresh once. */
    reset_test_state();
    assert(c1_linux_display_write_frame_fast(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_OK);
    assert(g_op_count == 1U && strcmp(g_ops[0].path, "device") == 0);
    c1_linux_display_invalidate_cache();
    /* Lease contention must not consume force_next_full. */
    g_op_count = 0U;
    g_lease_mode = 1;
    assert(c1_linux_display_write_frame_fast(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_OK);
    assert(g_op_count == 0U);
    g_lease_mode = 0;
    /* reset_cache alone must also preserve force_next_full. */
    c1_linux_display_reset_cache();
    /* Even an identical frame must perform a full refresh once. */
    assert(c1_linux_display_write_frame_fast(NULL, frame_a, sizeof(frame_a), sink) == C1_STATUS_OK);
    assert(g_op_count == 3U);
    assert(strcmp(g_ops[0].path, "fast_refresh_only") == 0 && g_ops[0].first_byte == '0');
    assert(strcmp(g_ops[1].path, "refresh") == 0 && g_ops[1].first_byte == '1');
    assert(strcmp(g_ops[2].path, "device") == 0 && g_ops[2].first_byte == 0xaa);
    /* Subsequent fast write with changed frame returns to fast device-only path. */
    g_op_count = 0U;
    assert(c1_linux_display_write_frame_fast(NULL, frame_b, sizeof(frame_b), sink) == C1_STATUS_OK);
    assert(g_op_count == 1U && strcmp(g_ops[0].path, "device") == 0 && g_ops[0].first_byte == 0x55);

    c1_linux_display_get_stats(&stats);
    assert(stats.writes == 7U);
    assert(stats.full_refreshes == 3U);
    assert(stats.unchanged_skips == 1U);
    assert(stats.lease_skips == 2U);
    return 0;
}
