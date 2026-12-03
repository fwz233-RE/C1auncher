#define _XOPEN_SOURCE 700
#define _POSIX_C_SOURCE 200809L

#include "epd/epd.h"
#include "security/sha256.h"

#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

#ifdef C1_EPD_RESPONSE_META_HEADER
#include C1_EPD_RESPONSE_META_HEADER
#endif

#if defined(C1_EPD_RESPONSE_EMBEDDED) && C1_EPD_RESPONSE_EMBEDDED
extern const unsigned char c1_epd_response_gz_data[];
extern const unsigned char c1_epd_response_gz_end[];
#endif

#define C1_EPD_RESPONSE_MAX_GZ_BYTES (4U * 1024U * 1024U)
#define C1_EPD_RESPONSE_EXTRACT_FSIZE_LIMIT (4U * 1024U * 1024U)

static void set_error(char *error, size_t error_size, const char *format, ...)
{
    va_list args;
    if (!error || error_size == 0U) return;
    va_start(args, format);
    (void)vsnprintf(error, error_size, format, args);
    va_end(args);
}

bool c1_epd_response_embedded(void)
{
#if defined(C1_EPD_RESPONSE_EMBEDDED) && C1_EPD_RESPONSE_EMBEDDED
    return true;
#else
    return false;
#endif
}

const char *c1_epd_response_digest(void)
{
#if defined(C1_EPD_RESPONSE_EMBEDDED) && C1_EPD_RESPONSE_EMBEDDED
    return C1_EPD_RESPONSE_BIN_SHA256;
#else
    return "";
#endif
}

size_t c1_epd_response_gz_size(void)
{
#if defined(C1_EPD_RESPONSE_EMBEDDED) && C1_EPD_RESPONSE_EMBEDDED
    return (size_t)(c1_epd_response_gz_end - c1_epd_response_gz_data);
#else
    return 0U;
#endif
}

static bool valid_hex64(const char *s)
{
    if (!s || strlen(s) != 64U) return false;
    for (size_t i = 0U; i < 64U; ++i) {
        char c = s[i];
        if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
    }
    return true;
}

static uint32_t read_le32(const uint8_t *p)
{
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) |
           ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

static bool storage_mounted(void)
{
    struct stat root_st, storage_st;
    return stat("/", &root_st) == 0 && lstat("/storage", &storage_st) == 0 &&
           S_ISDIR(storage_st.st_mode) && !S_ISLNK(storage_st.st_mode) &&
           root_st.st_dev != storage_st.st_dev;
}

static bool split_parent_dir(const char *path, char *parent, size_t parent_size)
{
    const char *slash;
    size_t len;

    if (!path || path[0] != '/') return false;
    slash = strrchr(path, '/');
    if (!slash || slash == path || slash[1] == '\0') return false;
    len = (size_t)(slash - path);
    if (len >= parent_size) return false;
    memcpy(parent, path, len);
    parent[len] = '\0';
    return true;
}

static bool ensure_dir_chain(const char *path, mode_t mode)
{
    char copy[PATH_MAX];
    size_t length;
    struct stat st;

    if (!path || path[0] != '/') return false;
    length = strlen(path);
    if (length < 2U || length >= sizeof(copy)) return false;
    memcpy(copy, path, length + 1U);

    for (size_t i = 1U; i <= length; ++i) {
        char saved;
        if (copy[i] != '/' && copy[i] != '\0') continue;
        saved = copy[i];
        copy[i] = '\0';
        if (mkdir(copy, mode) != 0 && errno != EEXIST) return false;
        if (lstat(copy, &st) != 0 || !S_ISDIR(st.st_mode) || S_ISLNK(st.st_mode)) return false;
        if (st.st_uid != 0 && st.st_uid != geteuid()) return false;
        copy[i] = saved;
    }
    return true;
}

static bool trusted_directory_chain(const char *path)
{
    char copy[PATH_MAX];
    struct stat info;
    size_t length;

    if (!path || path[0] != '/') return false;
    length = strlen(path);
    if (length < 2U || length >= sizeof(copy)) return false;
    memcpy(copy, path, length + 1U);

    for (size_t i = 1U; i <= length; ++i) {
        char saved;
        if (copy[i] != '/' && copy[i] != '\0') continue;
        saved = copy[i];
        copy[i] = '\0';
        if (lstat(copy, &info) != 0 || !S_ISDIR(info.st_mode) || S_ISLNK(info.st_mode) ||
            (info.st_uid != 0 && info.st_uid != geteuid()) ||
            ((info.st_mode & 0022U) && !(i < length && info.st_uid == 0 &&
                                         (info.st_mode & S_ISVTX)))) {
            return false;
        }
        copy[i] = saved;
    }
    return true;
}

static bool read_exact_fd(int fd, uint8_t *buf, size_t len)
{
    size_t off = 0U;
    while (off < len) {
        ssize_t n = read(fd, buf + off, len - off);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return false;
        off += (size_t)n;
    }
    return true;
}

static bool write_all_file(const char *path, const unsigned char *data, size_t size, mode_t mode)
{
    int fd = open(path, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, mode);
    size_t offset = 0U;

    if (fd < 0) return false;
    while (offset < size) {
        ssize_t n = write(fd, data + offset, size - offset);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) {
            close(fd);
            (void)unlink(path);
            return false;
        }
        offset += (size_t)n;
    }
    if (fchmod(fd, mode) != 0 || fsync(fd) != 0 || close(fd) != 0) {
        (void)unlink(path);
        return false;
    }
    return true;
}

static bool verify_response_file(const char *path, const char *expected_bin_sha256,
                                 bool verify_body)
{
    char parent[PATH_MAX];
    uint8_t header[C1_EPD_RESPONSE_HEADER_BYTES];
    char header_hex[C1_SHA256_HEX_SIZE];
    struct stat st;
    int fd;
    bool ok = false;

    if (!split_parent_dir(path, parent, sizeof(parent))) return false;
    if (!trusted_directory_chain(parent)) return false;

    fd = open(path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    if (fd < 0) return false;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) ||
        (st.st_uid != 0 && st.st_uid != geteuid()) ||
        (st.st_mode & 0022U) != 0 ||
        (uint64_t)st.st_size != (uint64_t)C1_EPD_RESPONSE_FILE_BYTES) {
        goto done;
    }

    if (!read_exact_fd(fd, header, sizeof(header))) goto done;
    if (memcmp(header, C1_EPD_RESPONSE_MAGIC, 8U) != 0 ||
        read_le32(header + 8U) != 1U ||
        read_le32(header + 12U) != C1_EPD_RESPONSE_DATA_BYTES) {
        goto done;
    }

    c1_sha256_hex(header + 16U, header_hex);
    if (expected_bin_sha256 != NULL && strcmp(header_hex, expected_bin_sha256) != 0) {
        goto done;
    }

    if (verify_body) {
        struct c1_sha256_context ctx;
        uint8_t chunk[8192];
        size_t remaining = C1_EPD_RESPONSE_DATA_BYTES;
        unsigned char actual[C1_SHA256_SIZE];
        char actual_hex[C1_SHA256_HEX_SIZE];

        c1_sha256_init(&ctx);
        while (remaining > 0U) {
            size_t want = remaining < sizeof(chunk) ? remaining : sizeof(chunk);
            if (!read_exact_fd(fd, chunk, want)) goto done;
            c1_sha256_update(&ctx, chunk, want);
            remaining -= want;
        }
        c1_sha256_final(&ctx, actual);
        if (memcmp(actual, header + 16U, C1_SHA256_SIZE) != 0) goto done;
        if (expected_bin_sha256 != NULL) {
            c1_sha256_hex(actual, actual_hex);
            if (strcmp(actual_hex, expected_bin_sha256) != 0) goto done;
        }
    }

    ok = true;

done:
    (void)close(fd);
    return ok;
}

static bool run_gzip_decompress(const char *src_gz_path, int dst_fd)
{
    const char *gzip_bin = access("/bin/gzip", X_OK) == 0 ? "/bin/gzip" : "gzip";
    pid_t child = fork();
    int status;
    pid_t waited;

    if (child < 0) return false;
    if (child == 0) {
        struct rlimit fsize = {
            C1_EPD_RESPONSE_EXTRACT_FSIZE_LIMIT,
            C1_EPD_RESPONSE_EXTRACT_FSIZE_LIMIT
        };
        int null_fd = open("/dev/null", O_RDWR);
        if (null_fd >= 0) {
            (void)dup2(null_fd, STDIN_FILENO);
            (void)dup2(null_fd, STDERR_FILENO);
            if (null_fd > STDERR_FILENO) (void)close(null_fd);
        }
        if (dup2(dst_fd, STDOUT_FILENO) < 0) _exit(126);
        if (dst_fd > STDERR_FILENO) (void)close(dst_fd);
        (void)setrlimit(RLIMIT_FSIZE, &fsize);
        (void)setenv("LC_ALL", "C", 1);
        execlp(gzip_bin, gzip_bin, "-dc", src_gz_path, (char *)NULL);
        _exit(127);
    }

    do {
        waited = waitpid(child, &status, 0);
    } while (waited < 0 && errno == EINTR);
    return waited == child && WIFEXITED(status) && WEXITSTATUS(status) == 0;
}

static void prune_stale_staging(const char *parent_dir)
{
    DIR *dir = opendir(parent_dir);
    struct dirent *entry;

    if (!dir) return;
    while ((entry = readdir(dir)) != NULL) {
        char child[PATH_MAX];
        int n;
        if (strncmp(entry->d_name, ".pixel_response.", 16U) != 0) continue;
        n = snprintf(child, sizeof(child), "%s/%s", parent_dir, entry->d_name);
        if (n > 0 && (size_t)n < sizeof(child)) (void)unlink(child);
    }
    (void)closedir(dir);
}

static bool fill_out_path(const char *path, char *out_path, size_t out_path_size)
{
    int n;
    if (!out_path || out_path_size == 0U) return true;
    n = snprintf(out_path, out_path_size, "%s", path);
    return n > 0 && (size_t)n < out_path_size;
}

bool c1_epd_response_prepare(const c1_epd_response_bundle_config *config,
                             char *out_path,
                             size_t out_path_size,
                             char *error,
                             size_t error_size)
{
    const char *dest_path = C1_EPD_DEFAULT_RESPONSE_PATH;
    const unsigned char *gz_data = NULL;
    size_t gz_size = 0U;
    const char *expected_gz_sha256 = NULL;
    const char *expected_bin_sha256 = NULL;
    bool require_storage = true;
    bool force_verify_body = false;
    char parent_dir[PATH_MAX];
    char lock_path[PATH_MAX];
    char stage_gz[PATH_MAX] = "";
    char stage_bin[PATH_MAX] = "";
    int lock_fd = -1;
    int stage_fd = -1;
    bool ok = false;
    int n;

    if (error && error_size > 0U) error[0] = '\0';
    if (config) {
        if (config->dest_path && config->dest_path[0] != '\0') dest_path = config->dest_path;
        gz_data = config->gz_data;
        gz_size = config->gz_size;
        expected_gz_sha256 = config->expected_gz_sha256;
        expected_bin_sha256 = config->expected_bin_sha256;
        require_storage = config->require_storage_mount;
        force_verify_body = config->force_verify_body;
    }

#if defined(C1_EPD_RESPONSE_EMBEDDED) && C1_EPD_RESPONSE_EMBEDDED
    if (!gz_data) {
        gz_data = c1_epd_response_gz_data;
        gz_size = (size_t)(c1_epd_response_gz_end - c1_epd_response_gz_data);
    }
    if (!expected_gz_sha256) {
        expected_gz_sha256 = C1_EPD_RESPONSE_GZ_SHA256;
    }
    if (!expected_bin_sha256) {
        expected_bin_sha256 = C1_EPD_RESPONSE_BIN_SHA256;
    }
#endif

    if (!gz_data || gz_size == 0U || gz_size > C1_EPD_RESPONSE_MAX_GZ_BYTES ||
        !valid_hex64(expected_gz_sha256) || !valid_hex64(expected_bin_sha256)) {
        set_error(error, error_size, "embedded EPD response table unavailable");
        return false;
    }

    if (!split_parent_dir(dest_path, parent_dir, sizeof(parent_dir))) {
        set_error(error, error_size, "invalid EPD response destination path");
        return false;
    }

    if (require_storage && !storage_mounted()) {
        set_error(error, error_size, "/storage is not mounted");
        return false;
    }

    /* Fast path: already extracted & header-verified -> never fault in .rodata blob. */
    if (verify_response_file(dest_path, expected_bin_sha256, force_verify_body)) {
        return fill_out_path(dest_path, out_path, out_path_size);
    }

    if (!ensure_dir_chain(parent_dir, 0755)) {
        set_error(error, error_size, "cannot prepare EPD response directory: %s", strerror(errno));
        return false;
    }

    n = snprintf(lock_path, sizeof(lock_path), "%s/.extract.lock", parent_dir);
    if (n < 0 || (size_t)n >= sizeof(lock_path)) {
        set_error(error, error_size, "EPD response lock path too long");
        return false;
    }
    lock_fd = open(lock_path, O_RDWR | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0600);
    if (lock_fd < 0) {
        set_error(error, error_size, "cannot open EPD response lock: %s", strerror(errno));
        return false;
    }
    while (flock(lock_fd, LOCK_EX) != 0) {
        if (errno != EINTR) {
            set_error(error, error_size, "cannot lock EPD response directory: %s", strerror(errno));
            goto done;
        }
    }

    /* Re-check after acquiring lock in case another process finished extraction. */
    if (verify_response_file(dest_path, expected_bin_sha256, force_verify_body)) {
        ok = fill_out_path(dest_path, out_path, out_path_size);
        goto done;
    }

    /* Verify integrity of the embedded gzip blob before touching disk. */
    {
        unsigned char digest[C1_SHA256_SIZE];
        char hex[C1_SHA256_HEX_SIZE];
        c1_sha256(gz_data, gz_size, digest);
        c1_sha256_hex(digest, hex);
        if (strcmp(hex, expected_gz_sha256) != 0) {
            set_error(error, error_size, "embedded EPD response gzip SHA-256 mismatch");
            goto done;
        }
    }

    n = snprintf(stage_gz, sizeof(stage_gz), "%s/.pixel_response.%ld.gz",
                 parent_dir, (long)getpid());
    if (n < 0 || (size_t)n >= sizeof(stage_gz)) {
        stage_gz[0] = '\0';
        set_error(error, error_size, "EPD response staging path too long");
        goto done;
    }
    n = snprintf(stage_bin, sizeof(stage_bin), "%s/.pixel_response.%ld.bin",
                 parent_dir, (long)getpid());
    if (n < 0 || (size_t)n >= sizeof(stage_bin)) {
        stage_bin[0] = '\0';
        set_error(error, error_size, "EPD response staging path too long");
        goto done;
    }

    (void)unlink(stage_gz);
    (void)unlink(stage_bin);
    if (!write_all_file(stage_gz, gz_data, gz_size, 0600)) {
        set_error(error, error_size, "failed writing EPD response gzip staging: %s", strerror(errno));
        goto done;
    }

    stage_fd = open(stage_bin, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0600);
    if (stage_fd < 0) {
        set_error(error, error_size, "failed creating EPD response staging file: %s", strerror(errno));
        goto done;
    }
    if (!run_gzip_decompress(stage_gz, stage_fd)) {
        set_error(error, error_size, "failed decompressing EPD response table via gzip");
        goto done;
    }
    (void)unlink(stage_gz);
    stage_gz[0] = '\0';

    if (fchmod(stage_fd, 0644) != 0 || fsync(stage_fd) != 0 || close(stage_fd) != 0) {
        stage_fd = -1;
        set_error(error, error_size, "failed syncing EPD response staging file: %s", strerror(errno));
        goto done;
    }
    stage_fd = -1;

    if (!verify_response_file(stage_bin, expected_bin_sha256, true)) {
        set_error(error, error_size, "extracted EPD response table failed SHA-256 verification");
        goto done;
    }

    if (rename(stage_bin, dest_path) != 0) {
        set_error(error, error_size, "failed publishing EPD response table: %s", strerror(errno));
        goto done;
    }
    stage_bin[0] = '\0';
    prune_stale_staging(parent_dir);
    ok = fill_out_path(dest_path, out_path, out_path_size);

done:
    if (stage_fd >= 0) (void)close(stage_fd);
    if (stage_gz[0]) (void)unlink(stage_gz);
    if (stage_bin[0]) (void)unlink(stage_bin);
    if (lock_fd >= 0) (void)close(lock_fd);
    return ok;
}
