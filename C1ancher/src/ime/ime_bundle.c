#define _XOPEN_SOURCE 700
#define _POSIX_C_SOURCE 200809L

#include "ime/ime_bundle.h"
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

#ifdef C1_IME_BUNDLE_META_HEADER
#include C1_IME_BUNDLE_META_HEADER
#endif

#if defined(C1_IME_BUNDLE_EMBEDDED) && C1_IME_BUNDLE_EMBEDDED
extern const unsigned char c1_ime_bundle_data[];
extern const unsigned char c1_ime_bundle_end[];
#endif

#define C1_IME_BUNDLE_TAG_LEN 16U
#define C1_IME_BUNDLE_MAX_ARCHIVE (24U * 1024U * 1024U)
#define C1_IME_BUNDLE_MAX_EXTRACT_FILE (32U * 1024U * 1024U)

static const char *const required_prebuilt_files[] = {
    "share/rime-data/default.yaml",
    "share/rime-data/luna_pinyin_simp.schema.yaml",
    "share/rime-data/build/default.yaml",
    "share/rime-data/build/luna_pinyin_simp.schema.yaml",
    "share/rime-data/build/luna_pinyin_simp.prism.bin",
    "share/rime-data/build/luna_pinyin.table.bin",
    "share/rime-data/build/luna_pinyin.reverse.bin",
    "share/rime-data/opencc/t2s_full.json",
    "share/rime-data/opencc/TSCharacters.ocd2",
    "share/rime-data/opencc/TSPhrases.ocd2",
    "share/rime-data/opencc/variants.txt",
    "share/rime-data/opencc/variants_ext.txt",
    "share/rime-data/opencc/variants_jp.txt"
};

static void set_error(char *error, size_t error_size, const char *format, ...)
{
    va_list args;
    if (!error || error_size == 0U) return;
    va_start(args, format);
    (void)vsnprintf(error, error_size, format, args);
    va_end(args);
}

bool c1_ime_bundle_embedded(void)
{
#if defined(C1_IME_BUNDLE_EMBEDDED) && C1_IME_BUNDLE_EMBEDDED
    return true;
#else
    return false;
#endif
}

const char *c1_ime_bundle_digest(void)
{
#if defined(C1_IME_BUNDLE_EMBEDDED) && C1_IME_BUNDLE_EMBEDDED
    return C1_IME_BUNDLE_SHA256;
#else
    return "";
#endif
}

size_t c1_ime_bundle_size(void)
{
#if defined(C1_IME_BUNDLE_EMBEDDED) && C1_IME_BUNDLE_EMBEDDED
    return (size_t)(c1_ime_bundle_end - c1_ime_bundle_data);
#else
    return 0U;
#endif
}

static bool valid_hex64(const char *s)
{
    size_t i;
    if (!s || strlen(s) != 64U) return false;
    for (i = 0U; i < 64U; ++i) {
        char c = s[i];
        if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
    }
    return true;
}

static bool storage_mounted(void)
{
    struct stat root_st, storage_st;
    return stat("/", &root_st) == 0 && lstat("/storage", &storage_st) == 0 &&
           S_ISDIR(storage_st.st_mode) && !S_ISLNK(storage_st.st_mode) &&
           root_st.st_dev != storage_st.st_dev;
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

static int remove_tree(const char *path)
{
    struct stat st;
    DIR *dir;
    struct dirent *entry;

    if (lstat(path, &st) != 0) return errno == ENOENT ? 0 : -1;
    if (!S_ISDIR(st.st_mode) || S_ISLNK(st.st_mode)) return unlink(path);
    (void)chmod(path, 0700);
    dir = opendir(path);
    if (!dir) return -1;
    while ((entry = readdir(dir)) != NULL) {
        char child[PATH_MAX];
        int n;
        if (strcmp(entry->d_name, ".") == 0 || strcmp(entry->d_name, "..") == 0) continue;
        n = snprintf(child, sizeof(child), "%s/%s", path, entry->d_name);
        if (n < 0 || (size_t)n >= sizeof(child) || remove_tree(child) != 0) {
            closedir(dir);
            return -1;
        }
    }
    if (closedir(dir) != 0) return -1;
    return rmdir(path);
}

static bool verify_regular_nonempty(const char *path, bool executable)
{
    struct stat st;
    if (lstat(path, &st) != 0 || !S_ISREG(st.st_mode) || S_ISLNK(st.st_mode)) return false;
    if (st.st_uid != geteuid() || st.st_size <= 0 || (st.st_mode & 0022U) != 0) return false;
    if (executable && !(st.st_mode & S_IXUSR)) return false;
    return true;
}

static bool verify_version_tree(const char *version_dir, const char *expected_sha256,
                                bool require_prebuilt_files)
{
    char path[PATH_MAX];
    char marker[80];
    int fd, n;
    ssize_t count;

    if (!trusted_directory_chain(version_dir)) return false;

    if (expected_sha256 != NULL) {
        n = snprintf(path, sizeof(path), "%s/.bundle-sha256", version_dir);
        if (n < 0 || (size_t)n >= sizeof(path)) return false;
        fd = open(path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
        if (fd < 0) return false;
        memset(marker, 0, sizeof(marker));
        count = read(fd, marker, sizeof(marker) - 1U);
        close(fd);
        if (count != 65 || marker[64] != '\n' || memcmp(marker, expected_sha256, 64U) != 0) {
            return false;
        }
    }

    n = snprintf(path, sizeof(path), "%s/bin/c1-ime-service", version_dir);
    if (n < 0 || (size_t)n >= sizeof(path) || !verify_regular_nonempty(path, true)) return false;

    n = snprintf(path, sizeof(path), "%s/share/rime-data", version_dir);
    if (n < 0 || (size_t)n >= sizeof(path) || !trusted_directory_chain(path)) return false;

    if (require_prebuilt_files) {
        for (size_t i = 0U; i < sizeof(required_prebuilt_files) / sizeof(required_prebuilt_files[0]); ++i) {
            n = snprintf(path, sizeof(path), "%s/%s", version_dir, required_prebuilt_files[i]);
            if (n < 0 || (size_t)n >= sizeof(path) || !verify_regular_nonempty(path, false)) {
                return false;
            }
        }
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

static bool run_tar_extract(const char *archive_path, const char *dest_dir)
{
    const char *tar_bin = access("/bin/tar", X_OK) == 0 ? "/bin/tar" : "tar";
    pid_t child = fork();
    int status;
    pid_t waited;

    if (child < 0) return false;
    if (child == 0) {
        struct rlimit fsize = {C1_IME_BUNDLE_MAX_EXTRACT_FILE, C1_IME_BUNDLE_MAX_EXTRACT_FILE};
        int null_fd = open("/dev/null", O_RDWR);
        if (null_fd >= 0) {
            (void)dup2(null_fd, STDIN_FILENO);
            (void)dup2(null_fd, STDOUT_FILENO);
            (void)dup2(null_fd, STDERR_FILENO);
            if (null_fd > STDERR_FILENO) close(null_fd);
        }
        (void)setrlimit(RLIMIT_FSIZE, &fsize);
        (void)setenv("LC_ALL", "C", 1);
        execlp(tar_bin, tar_bin, "-xzf", archive_path, "-C", dest_dir, (char *)NULL);
        _exit(127);
    }
    do {
        waited = waitpid(child, &status, 0);
    } while (waited < 0 && errno == EINTR);
    return waited == child && WIFEXITED(status) && WEXITSTATUS(status) == 0;
}

static bool normalize_extracted_permissions(const char *root)
{
    struct stat st;
    DIR *dir;
    struct dirent *entry;

    if (lstat(root, &st) != 0 || S_ISLNK(st.st_mode)) return false;
    if (S_ISDIR(st.st_mode)) {
        if (chmod(root, 0755) != 0) return false;
        dir = opendir(root);
        if (!dir) return false;
        while ((entry = readdir(dir)) != NULL) {
            char child[PATH_MAX];
            int n;
            if (strcmp(entry->d_name, ".") == 0 || strcmp(entry->d_name, "..") == 0) continue;
            n = snprintf(child, sizeof(child), "%s/%s", root, entry->d_name);
            if (n < 0 || (size_t)n >= sizeof(child) || !normalize_extracted_permissions(child)) {
                closedir(dir);
                return false;
            }
        }
        return closedir(dir) == 0;
    }
    if (!S_ISREG(st.st_mode)) return false;
    return chmod(root, (st.st_mode & S_IXUSR) ? 0755 : 0644) == 0;
}

static bool update_current_symlink(const char *runtime_root, const char *version_tag)
{
    char target[64], temp_link[PATH_MAX], final_link[PATH_MAX];
    int n;

    n = snprintf(target, sizeof(target), "versions/%s", version_tag);
    if (n < 0 || (size_t)n >= sizeof(target)) return false;
    n = snprintf(temp_link, sizeof(temp_link), "%s/.current.%ld.tmp", runtime_root, (long)getpid());
    if (n < 0 || (size_t)n >= sizeof(temp_link)) return false;
    n = snprintf(final_link, sizeof(final_link), "%s/current", runtime_root);
    if (n < 0 || (size_t)n >= sizeof(final_link)) return false;

    (void)unlink(temp_link);
    if (symlink(target, temp_link) != 0) return false;
    if (rename(temp_link, final_link) != 0) {
        (void)unlink(temp_link);
        return false;
    }
    return true;
}

static void prune_obsolete_entries(const char *runtime_root, const char *keep_tag)
{
    char versions_dir[PATH_MAX];
    DIR *dir;
    struct dirent *entry;
    int n;

    /* Prune old extracted versions other than the active digest tag. */
    n = snprintf(versions_dir, sizeof(versions_dir), "%s/versions", runtime_root);
    if (n > 0 && (size_t)n < sizeof(versions_dir) && (dir = opendir(versions_dir)) != NULL) {
        while ((entry = readdir(dir)) != NULL) {
            char child[PATH_MAX];
            if (strcmp(entry->d_name, ".") == 0 || strcmp(entry->d_name, "..") == 0 ||
                strcmp(entry->d_name, keep_tag) == 0) {
                continue;
            }
            n = snprintf(child, sizeof(child), "%s/%s", versions_dir, entry->d_name);
            if (n > 0 && (size_t)n < sizeof(child)) (void)remove_tree(child);
        }
        closedir(dir);
    }

    /* Clean up abandoned staging/trash directories left by interrupted runs. */
    dir = opendir(runtime_root);
    if (dir != NULL) {
        while ((entry = readdir(dir)) != NULL) {
            char child[PATH_MAX];
            if (strncmp(entry->d_name, ".stage.", 7U) != 0 &&
                strncmp(entry->d_name, ".trash.", 7U) != 0) {
                continue;
            }
            n = snprintf(child, sizeof(child), "%s/%s", runtime_root, entry->d_name);
            if (n > 0 && (size_t)n < sizeof(child)) (void)remove_tree(child);
        }
        closedir(dir);
    }
}

static bool fill_outputs(const char *version_dir, char *exe_path, size_t exe_size,
                         char *shared_path, size_t shared_size)
{
    int n1, n2;
    if (exe_path && exe_size > 0U) {
        n1 = snprintf(exe_path, exe_size, "%s/bin/c1-ime-service", version_dir);
        if (n1 < 0 || (size_t)n1 >= exe_size) return false;
    }
    if (shared_path && shared_size > 0U) {
        n2 = snprintf(shared_path, shared_size, "%s/share/rime-data", version_dir);
        if (n2 < 0 || (size_t)n2 >= shared_size) return false;
    }
    return true;
}

bool c1_ime_bundle_prepare(const c1_ime_bundle_config *config,
                           char *exe_path, size_t exe_size,
                           char *shared_path, size_t shared_size,
                           char *error, size_t error_size)
{
    const char *runtime_root = C1_IME_RUNTIME_ROOT;
    const unsigned char *archive_data = NULL;
    size_t archive_size = 0U;
    const char *expected_sha256 = NULL;
    bool require_storage = true;
    bool require_prebuilt = true;
    char tag[C1_IME_BUNDLE_TAG_LEN + 1U];
    char versions_dir[PATH_MAX], version_dir[PATH_MAX], lock_path[PATH_MAX];
    char stage_dir[PATH_MAX] = "", stage_tar[PATH_MAX], stage_tree[PATH_MAX], marker_path[PATH_MAX];
    int lock_fd = -1;
    bool ok = false;
    int n;

    if (error && error_size > 0U) error[0] = '\0';
    if (config) {
        if (config->runtime_root) runtime_root = config->runtime_root;
        archive_data = config->archive_data;
        archive_size = config->archive_size;
        expected_sha256 = config->expected_sha256;
        require_storage = config->require_storage_mount;
        require_prebuilt = config->require_prebuilt_files;
    }

#if defined(C1_IME_BUNDLE_EMBEDDED) && C1_IME_BUNDLE_EMBEDDED
    if (!archive_data) {
        archive_data = c1_ime_bundle_data;
        archive_size = (size_t)(c1_ime_bundle_end - c1_ime_bundle_data);
    }
    if (!expected_sha256) {
        expected_sha256 = C1_IME_BUNDLE_SHA256;
    }
#endif

    if (!archive_data || archive_size == 0U || archive_size > C1_IME_BUNDLE_MAX_ARCHIVE ||
        !valid_hex64(expected_sha256)) {
        set_error(error, error_size, "embedded IME bundle unavailable");
        return false;
    }

    if (require_storage && !storage_mounted()) {
        set_error(error, error_size, "/storage is not mounted");
        return false;
    }

    memcpy(tag, expected_sha256, C1_IME_BUNDLE_TAG_LEN);
    tag[C1_IME_BUNDLE_TAG_LEN] = '\0';

    if (!ensure_dir_chain(runtime_root, 0755)) {
        set_error(error, error_size, "cannot prepare IME runtime root: %s", strerror(errno));
        return false;
    }
    n = snprintf(versions_dir, sizeof(versions_dir), "%s/versions", runtime_root);
    if (n < 0 || (size_t)n >= sizeof(versions_dir) || !ensure_dir_chain(versions_dir, 0755)) {
        set_error(error, error_size, "cannot prepare IME versions dir");
        return false;
    }
    n = snprintf(version_dir, sizeof(version_dir), "%s/%s", versions_dir, tag);
    if (n < 0 || (size_t)n >= sizeof(version_dir)) {
        set_error(error, error_size, "IME version path too long");
        return false;
    }

    /* Fast path: already extracted & verified -> never fault in archive .rodata. */
    if (verify_version_tree(version_dir, expected_sha256, require_prebuilt)) {
        (void)update_current_symlink(runtime_root, tag);
        return fill_outputs(version_dir, exe_path, exe_size, shared_path, shared_size);
    }

    /* Serialize cold extraction across processes. */
    n = snprintf(lock_path, sizeof(lock_path), "%s/.extract.lock", runtime_root);
    if (n < 0 || (size_t)n >= sizeof(lock_path)) {
        set_error(error, error_size, "IME lock path too long");
        return false;
    }
    lock_fd = open(lock_path, O_RDWR | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0600);
    if (lock_fd < 0) {
        set_error(error, error_size, "cannot open IME extract lock: %s", strerror(errno));
        return false;
    }
    while (flock(lock_fd, LOCK_EX) != 0) {
        if (errno != EINTR) {
            set_error(error, error_size, "cannot lock IME runtime: %s", strerror(errno));
            goto done;
        }
    }

    /* Re-check after acquiring lock in case another process finished extraction. */
    if (verify_version_tree(version_dir, expected_sha256, require_prebuilt)) {
        (void)update_current_symlink(runtime_root, tag);
        ok = fill_outputs(version_dir, exe_path, exe_size, shared_path, shared_size);
        goto done;
    }

    /* Verify integrity of the embedded archive before touching disk. */
    {
        unsigned char digest[C1_SHA256_SIZE];
        char hex[C1_SHA256_HEX_SIZE];
        c1_sha256(archive_data, archive_size, digest);
        c1_sha256_hex(digest, hex);
        if (strcmp(hex, expected_sha256) != 0) {
            set_error(error, error_size, "embedded IME archive SHA-256 mismatch");
            goto done;
        }
    }

    n = snprintf(stage_dir, sizeof(stage_dir), "%s/.stage.%ld", runtime_root, (long)getpid());
    if (n < 0 || (size_t)n >= sizeof(stage_dir)) {
        set_error(error, error_size, "IME staging path too long");
        goto done;
    }
    (void)remove_tree(stage_dir);
    if (mkdir(stage_dir, 0700) != 0) {
        set_error(error, error_size, "cannot create IME staging dir: %s", strerror(errno));
        stage_dir[0] = '\0';
        goto done;
    }

    n = snprintf(stage_tar, sizeof(stage_tar), "%s/bundle.tar.gz", stage_dir);
    if (n < 0 || (size_t)n >= sizeof(stage_tar)) goto done;
    n = snprintf(stage_tree, sizeof(stage_tree), "%s/tree", stage_dir);
    if (n < 0 || (size_t)n >= sizeof(stage_tree) || mkdir(stage_tree, 0755) != 0) goto done;

    if (!write_all_file(stage_tar, archive_data, archive_size, 0600)) {
        set_error(error, error_size, "failed writing IME archive to staging: %s", strerror(errno));
        goto done;
    }
    if (!run_tar_extract(stage_tar, stage_tree)) {
        set_error(error, error_size, "failed extracting IME archive via tar");
        goto done;
    }
    (void)unlink(stage_tar);

    if (!normalize_extracted_permissions(stage_tree)) {
        set_error(error, error_size, "extracted IME tree contains unsafe files");
        goto done;
    }
    n = snprintf(marker_path, sizeof(marker_path), "%s/.bundle-sha256", stage_tree);
    if (n < 0 || (size_t)n >= sizeof(marker_path)) goto done;
    {
        unsigned char marker_line[65];
        memcpy(marker_line, expected_sha256, 64U);
        marker_line[64] = (unsigned char)'\n';
        if (!write_all_file(marker_path, marker_line, sizeof(marker_line), 0644)) {
            set_error(error, error_size, "failed writing IME digest marker");
            goto done;
        }
    }

    if (!verify_version_tree(stage_tree, expected_sha256, require_prebuilt)) {
        set_error(error, error_size, "extracted IME runtime failed verification");
        goto done;
    }

    /* Replace any damaged preexisting directory at version_dir atomically. */
    {
        struct stat existing;
        if (lstat(version_dir, &existing) == 0) {
            char trash[PATH_MAX];
            n = snprintf(trash, sizeof(trash), "%s/.trash.%ld", runtime_root, (long)getpid());
            if (n > 0 && (size_t)n < sizeof(trash)) {
                (void)remove_tree(trash);
                if (rename(version_dir, trash) == 0) (void)remove_tree(trash);
                else (void)remove_tree(version_dir);
            } else {
                (void)remove_tree(version_dir);
            }
        }
    }

    if (rename(stage_tree, version_dir) != 0) {
        set_error(error, error_size, "failed publishing IME runtime version: %s", strerror(errno));
        goto done;
    }
    if (!update_current_symlink(runtime_root, tag)) {
        set_error(error, error_size, "failed updating IME current symlink: %s", strerror(errno));
        goto done;
    }
    prune_obsolete_entries(runtime_root, tag);
    ok = fill_outputs(version_dir, exe_path, exe_size, shared_path, shared_size);

done:
    if (stage_dir[0]) (void)remove_tree(stage_dir);
    if (lock_fd >= 0) close(lock_fd);
    return ok;
}

bool c1_ime_bundle_resolve(const char *runtime_root,
                           char *exe_path, size_t exe_size,
                           char *shared_path, size_t shared_size)
{
    char current[PATH_MAX], target[64], base[PATH_MAX];
    struct stat st;
    ssize_t len;
    int n;

    if (!runtime_root) runtime_root = C1_IME_RUNTIME_ROOT;
    if (!trusted_directory_chain(runtime_root)) return false;
    n = snprintf(current, sizeof(current), "%s/current", runtime_root);
    if (n < 0 || (size_t)n >= sizeof(current)) return false;
    if (lstat(current, &st) != 0 || !S_ISLNK(st.st_mode) || st.st_uid != geteuid()) return false;
    len = readlink(current, target, sizeof(target) - 1U);
    if (len < 10 || (size_t)len >= sizeof(target) - 1U) return false;
    target[len] = '\0';
    if (strncmp(target, "versions/", 9U) != 0 || strstr(target + 9U, "..") != NULL) return false;
    n = snprintf(base, sizeof(base), "%s/%s", runtime_root, target);
    if (n < 0 || (size_t)n >= sizeof(base)) return false;
    if (!verify_version_tree(base, NULL, false)) return false;
    return fill_outputs(base, exe_path, exe_size, shared_path, shared_size);
}
