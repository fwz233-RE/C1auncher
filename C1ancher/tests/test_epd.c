#define _GNU_SOURCE 1

#include "epd/epd.h"
#include "security/sha256.h"

#include <assert.h>
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

typedef struct {
    uint64_t now_us;
    int busy_ticks;
    int abort_after_writes;
    int write_count;
    int reset_count;
    int full_clear_count;
    int hv_on_count;
    int hv_off_count;
    int deep_sleep_count;
    int plane24_bytes;
    int plane26_bytes;
    uint8_t last_ctrl;
    int last_touched;
    int last_hv_on;
    int last_asleep;
} mock_bus_ctx;

static int mock_write(void *v, uint8_t cmd, const uint8_t *data, size_t len)
{
    mock_bus_ctx *m = (mock_bus_ctx *)v;
    m->write_count++;
    if (cmd == 0x22U && data != NULL && len == 1U) {
        m->last_ctrl = data[0];
    } else if (cmd == 0x20U) {
        m->busy_ticks = 2; /* simulate rising then falling BUSY */
        if (m->last_ctrl == 0xf7U) m->full_clear_count++;
        if (m->last_ctrl == 0xc0U) m->hv_on_count++;
        if (m->last_ctrl == 0x03U) m->hv_off_count++;
    } else if (cmd == 0x10U && data != NULL && len == 1U && data[0] == 0x01U) {
        m->deep_sleep_count++;
    } else if (cmd == 0x24U) {
        m->plane24_bytes += (int)len;
    } else if (cmd == 0x26U) {
        m->plane26_bytes += (int)len;
    }
    return 0;
}

static void mock_reset(void *v)
{
    mock_bus_ctx *m = (mock_bus_ctx *)v;
    m->reset_count++;
    m->busy_ticks = 0;
}

static int mock_busy(void *v)
{
    mock_bus_ctx *m = (mock_bus_ctx *)v;
    if (m->busy_ticks > 0) {
        m->busy_ticks--;
        return 1;
    }
    return 0;
}

static uint64_t mock_time_us(void *v)
{
    mock_bus_ctx *m = (mock_bus_ctx *)v;
    m->now_us += 100ULL;
    return m->now_us;
}

static void mock_sleep_us(void *v, uint32_t us)
{
    mock_bus_ctx *m = (mock_bus_ctx *)v;
    m->now_us += (uint64_t)us;
}

static int mock_should_abort(void *v)
{
    mock_bus_ctx *m = (mock_bus_ctx *)v;
    return (m->abort_after_writes > 0 && m->write_count >= m->abort_after_writes) ? 1 : 0;
}

static void mock_power_state(void *v, int touched, int hv_on, int asleep)
{
    mock_bus_ctx *m = (mock_bus_ctx *)v;
    if (touched) m->last_touched = 1;
    m->last_hv_on = hv_on;
    m->last_asleep = asleep;
}

static c1_epd_bus make_mock_bus(mock_bus_ctx *m)
{
    c1_epd_bus b;
    memset(m, 0, sizeof(*m));
    memset(&b, 0, sizeof(b));
    b.ctx = m;
    b.write = mock_write;
    b.reset = mock_reset;
    b.busy = mock_busy;
    b.time_us = mock_time_us;
    b.sleep_us = mock_sleep_us;
    b.should_abort = mock_should_abort;
    b.on_power_state = mock_power_state;
    return b;
}

static void test_static_gray32_modes(void)
{
    mock_bus_ctx m;
    c1_epd_bus bus = make_mock_bus(&m);
    c1_epd_engine *e = (c1_epd_engine *)calloc(1U, sizeof(*e));
    uint8_t *ranks = (uint8_t *)calloc(C1_EPD_PIXELS, 1U);
    c1_epd_region reg = {10U, 10U, 50U, 40U};
    unsigned i;

    assert(e != NULL && ranks != NULL);
    c1_epd_engine_init(e, &bus);

    /* Reject out-of-range rank > 31 without touching bus */
    ranks[0] = 32U;
    assert(c1_epd_render_static_gray32(e, ranks, C1_EPD_CLEAR_NATIVE, NULL) != 0);
    assert(m.reset_count == 0 && m.write_count == 0);

    /* Valid ramp with native clear */
    for (i = 0U; i < C1_EPD_PIXELS; ++i) ranks[i] = (uint8_t)(i % 32U);
    assert(c1_epd_render_static_gray32(e, ranks, C1_EPD_CLEAR_NATIVE, NULL) == 0);
    assert(m.reset_count == 1);
    assert(m.full_clear_count == 1);
    assert(m.hv_on_count == 1);
    assert(m.hv_off_count == 1);
    assert(m.deep_sleep_count == 1);
    assert(m.last_hv_on == 0 && m.last_asleep == 1);

    /* Fast white clear with region: no 0xf7 full clear, dramatically less plane traffic */
    memset(&m, 0, sizeof(m));
    assert(c1_epd_render_static_gray32(e, ranks, C1_EPD_CLEAR_FAST_WHITE, &reg) == 0);
    assert(m.full_clear_count == 0);
    assert(m.hv_on_count == 1 && m.hv_off_count == 1 && m.deep_sleep_count == 1);
    assert(m.last_hv_on == 0 && m.last_asleep == 1);
    /* Dirty column windowing should send far less than 31 * 5624 bytes */
    assert(m.plane26_bytes < (int)(20U * C1_EPD_FRAME_BYTES));

    /* Abort mid-render MUST still power off HV and enter deep sleep */
    memset(&m, 0, sizeof(m));
    m.abort_after_writes = 35;
    assert(c1_epd_render_static_gray32(e, ranks, C1_EPD_CLEAR_FAST_WHITE, NULL) == -2);
    assert(m.hv_off_count == 1 && m.deep_sleep_count == 1);
    assert(m.last_hv_on == 0 && m.last_asleep == 1);

    free(ranks);
    free(e);
}

static void test_fast_bw_ui(void)
{
    mock_bus_ctx m;
    c1_epd_bus bus = make_mock_bus(&m);
    c1_epd_engine *e = (c1_epd_engine *)calloc(1U, sizeof(*e));
    uint8_t frame[C1_EPD_FRAME_BYTES];

    assert(e != NULL);
    c1_epd_engine_init(e, &bus);
    memset(frame, 0xaa, sizeof(frame));

    assert(c1_epd_render_fast_bw(e, frame, false) == 0);
    assert(m.hv_on_count == 1 && m.hv_off_count == 1 && m.deep_sleep_count == 1);
    assert(m.last_hv_on == 0 && m.last_asleep == 1);

    /* Identical frame skips all hardware I/O */
    memset(&m, 0, sizeof(m));
    assert(c1_epd_render_fast_bw(e, frame, false) == 0);
    assert(m.write_count == 0);

    /* Modified frame runs diff update and powers off cleanly */
    frame[100] ^= 0xffU;
    assert(c1_epd_render_fast_bw(e, frame, false) == 0);
    assert(m.hv_on_count == 1 && m.hv_off_count == 1 && m.deep_sleep_count == 1);

    free(e);
}

static void test_dynamic_session(void)
{
    mock_bus_ctx m;
    c1_epd_bus bus = make_mock_bus(&m);
    c1_epd_engine *e = (c1_epd_engine *)calloc(1U, sizeof(*e));
    uint16_t *table = (uint16_t *)calloc(C1_EPD_RESPONSE_ENTRIES, sizeof(uint16_t));
    uint8_t *ranks = (uint8_t *)calloc(C1_EPD_PIXELS, 1U);
    unsigned i;

    assert(e != NULL && table != NULL && ranks != NULL);
    /* Populate synthetic response entries: code=2 (black push), pred=200 */
    for (i = 0U; i < C1_EPD_RESPONSE_ENTRIES; ++i) {
        table[i] = (uint16_t)((2U << 13) | 200U);
    }
    for (i = 0U; i < C1_EPD_PIXELS; ++i) ranks[i] = (uint8_t)((i % 16U) + 8U);

    c1_epd_engine_init(e, &bus);
    assert(c1_epd_dynamic_begin(e, table, true) == 0);
    assert(m.full_clear_count == 1 && m.hv_on_count == 1 && m.last_hv_on == 1);

    assert(c1_epd_dynamic_step(e, ranks, 0ULL) == 0);
    assert(c1_epd_dynamic_step(e, ranks, 0ULL) == 0);
    assert(e->dynamic_scans == 2U);

    assert(c1_epd_dynamic_end(e) == 0);
    assert(m.hv_off_count == 1 && m.deep_sleep_count == 1);
    assert(m.last_hv_on == 0 && m.last_asleep == 1 && !e->dynamic_active);

    free(ranks);
    free(table);
    free(e);
}

static void test_response_loader(void)
{
    char path[] = "/tmp/c1epd-resp-test-XXXXXX";
    int fd = mkstemp(path);
    uint8_t *buf = (uint8_t *)calloc(1U, C1_EPD_RESPONSE_FILE_BYTES);
    unsigned char digest[C1_SHA256_SIZE];
    c1_epd_response_map map;
    char err[128] = "";
    ssize_t written;

    assert(fd >= 0 && buf != NULL);
    memcpy(buf, C1_EPD_RESPONSE_MAGIC, 8U);
    buf[8] = 1U; /* version = 1 LE */
    buf[12] = (uint8_t)(C1_EPD_RESPONSE_DATA_BYTES & 0xffU);
    buf[13] = (uint8_t)((C1_EPD_RESPONSE_DATA_BYTES >> 8) & 0xffU);
    buf[14] = (uint8_t)((C1_EPD_RESPONSE_DATA_BYTES >> 16) & 0xffU);
    buf[15] = (uint8_t)((C1_EPD_RESPONSE_DATA_BYTES >> 24) & 0xffU);
    buf[C1_EPD_RESPONSE_HEADER_BYTES + 42U] = 0x5aU;
    c1_sha256(buf + C1_EPD_RESPONSE_HEADER_BYTES, C1_EPD_RESPONSE_DATA_BYTES, digest);
    memcpy(buf + 16U, digest, C1_SHA256_SIZE);

    written = write(fd, buf, C1_EPD_RESPONSE_FILE_BYTES);
    assert(written == (ssize_t)C1_EPD_RESPONSE_FILE_BYTES);
    (void)close(fd);

    /* Valid file loads cleanly */
    assert(c1_epd_response_load(path, &map, err, sizeof(err)) == 0);
    assert(map.table != NULL);
    assert(((const uint8_t *)map.table)[42] == 0x5aU);
    c1_epd_response_unload(&map);

    /* Tampering with 1 byte fails SHA-256 check */
    buf[C1_EPD_RESPONSE_HEADER_BYTES + 42U] ^= 0x01U;
    fd = open(path, O_WRONLY | O_TRUNC);
    assert(fd >= 0);
    assert(write(fd, buf, C1_EPD_RESPONSE_FILE_BYTES) == (ssize_t)C1_EPD_RESPONSE_FILE_BYTES);
    (void)close(fd);
    assert(c1_epd_response_load(path, &map, err, sizeof(err)) != 0);
    assert(strstr(err, "sha256") != NULL);

    (void)unlink(path);
    free(buf);
}

static void remove_tree_recursive(const char *path)
{
    struct stat st;
    if (lstat(path, &st) != 0) return;
    if (!S_ISDIR(st.st_mode) || S_ISLNK(st.st_mode)) {
        (void)unlink(path);
        return;
    }
    (void)chmod(path, 0700);
    DIR *dir = opendir(path);
    if (dir) {
        struct dirent *entry;
        while ((entry = readdir(dir)) != NULL) {
            char child[PATH_MAX];
            if (strcmp(entry->d_name, ".") == 0 || strcmp(entry->d_name, "..") == 0) continue;
            (void)snprintf(child, sizeof(child), "%s/%s", path, entry->d_name);
            remove_tree_recursive(child);
        }
        (void)closedir(dir);
    }
    (void)rmdir(path);
}

static void test_embedded_response_bundle(void)
{
    char root[] = "/tmp/c1epd-bundle-test-XXXXXX";
    char share_dir[256], dest[512], stale[512], decoy[256], out_path[512];
    char err[256] = "";
    c1_epd_response_bundle_config cfg;
    c1_epd_response_map map;
    struct stat st_before, st_after;

    assert(c1_epd_response_embedded());
    assert(strlen(c1_epd_response_digest()) == 64U);
    assert(c1_epd_response_gz_size() > 0U);

    assert(mkdtemp(root) != NULL);
    (void)snprintf(share_dir, sizeof(share_dir), "%s/share/c1epd", root);
    (void)snprintf(dest, sizeof(dest), "%s/pixel_response.bin", share_dir);
    (void)snprintf(stale, sizeof(stale), "%s/.pixel_response.99999.bin", share_dir);
    (void)snprintf(decoy, sizeof(decoy), "%s/decoy.txt", root);

    /* Seed a stale staging file to verify cleanup after extraction. */
    assert(mkdir(root, 0755) != 0 && errno == EEXIST);
    {
        char share_parent[PATH_MAX];
        (void)snprintf(share_parent, sizeof(share_parent), "%s/share", root);
        assert(mkdir(share_parent, 0755) == 0);
        assert(mkdir(share_dir, 0755) == 0);
        int sfd = open(stale, O_WRONLY | O_CREAT | O_EXCL, 0600);
        assert(sfd >= 0);
        (void)close(sfd);
    }

    memset(&cfg, 0, sizeof(cfg));
    cfg.dest_path = dest;
    cfg.require_storage_mount = false;

    /* 1. Cold extraction produces valid C1RESP01 file and prunes stale temp file. */
    assert(c1_epd_response_prepare(&cfg, out_path, sizeof(out_path), err, sizeof(err)));
    assert(strcmp(out_path, dest) == 0);
    assert(err[0] == '\0');
    assert(lstat(dest, &st_before) == 0 && S_ISREG(st_before.st_mode));
    assert((st_before.st_mode & 0777) == 0644);
    assert((uint64_t)st_before.st_size == (uint64_t)C1_EPD_RESPONSE_FILE_BYTES);
    assert(lstat(stale, &st_after) != 0 && errno == ENOENT);
    assert(c1_epd_response_load(dest, &map, err, sizeof(err)) == 0);
    assert(map.table != NULL);
    c1_epd_response_unload(&map);

    /* 2. Warm fast-path preserves inode without re-extracting. */
    assert(c1_epd_response_prepare(&cfg, out_path, sizeof(out_path), err, sizeof(err)));
    assert(lstat(dest, &st_after) == 0 && st_after.st_ino == st_before.st_ino);

    /* 3. Self-healing when deleted. */
    assert(unlink(dest) == 0);
    assert(c1_epd_response_prepare(&cfg, out_path, sizeof(out_path), err, sizeof(err)));
    assert(c1_epd_response_load(dest, &map, err, sizeof(err)) == 0);
    c1_epd_response_unload(&map);

    /* 4. Self-healing when payload byte is corrupted while header stays intact. */
    {
        int fd = open(dest, O_RDWR);
        uint8_t byte = 0U;
        assert(fd >= 0);
        assert(pread(fd, &byte, 1U, (off_t)(C1_EPD_RESPONSE_HEADER_BYTES + 123U)) == 1);
        byte ^= 0xffU;
        assert(pwrite(fd, &byte, 1U, (off_t)(C1_EPD_RESPONSE_HEADER_BYTES + 123U)) == 1);
        (void)close(fd);
    }
    assert(c1_epd_response_load(dest, &map, err, sizeof(err)) != 0);
    assert(strstr(err, "sha256") != NULL);
    cfg.force_verify_body = true;
    assert(c1_epd_response_prepare(&cfg, out_path, sizeof(out_path), err, sizeof(err)));
    cfg.force_verify_body = false;
    assert(c1_epd_response_load(dest, &map, err, sizeof(err)) == 0);
    c1_epd_response_unload(&map);

    /* 5. Symlink at destination is atomically replaced without modifying target. */
    {
        int dfd = open(decoy, O_WRONLY | O_CREAT | O_EXCL, 0644);
        char check[16] = "";
        assert(dfd >= 0);
        assert(write(dfd, "keep-me", 7U) == 7);
        (void)close(dfd);
        assert(unlink(dest) == 0);
        assert(symlink(decoy, dest) == 0);
        assert(c1_epd_response_prepare(&cfg, out_path, sizeof(out_path), err, sizeof(err)));
        assert(lstat(dest, &st_after) == 0 && S_ISREG(st_after.st_mode));
        dfd = open(decoy, O_RDONLY);
        assert(dfd >= 0);
        assert(read(dfd, check, sizeof(check)) == 7);
        assert(memcmp(check, "keep-me", 7U) == 0);
        (void)close(dfd);
    }

    /* 6. Reject mismatched gzip SHA-256 without overwriting active valid file. */
    {
        c1_epd_response_bundle_config bad_cfg = cfg;
        assert(lstat(dest, &st_before) == 0);
        bad_cfg.expected_gz_sha256 =
            "0000000000000000000000000000000000000000000000000000000000000000";
        bad_cfg.expected_bin_sha256 =
            "1111111111111111111111111111111111111111111111111111111111111111";
        assert(!c1_epd_response_prepare(&bad_cfg, out_path, sizeof(out_path), err, sizeof(err)));
        assert(strstr(err, "SHA-256") != NULL);
        assert(lstat(dest, &st_after) == 0 && st_after.st_ino == st_before.st_ino);
    }

    remove_tree_recursive(root);
}

int main(void)
{
    test_static_gray32_modes();
    test_fast_bw_ui();
    test_dynamic_session();
    test_response_loader();
    test_embedded_response_bundle();
    return 0;
}
