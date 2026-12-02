#define _XOPEN_SOURCE 700
#define _POSIX_C_SOURCE 200809L

#include "ime/ime_bundle.h"
#include "services/input_service.h"

#include <assert.h>
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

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
            if (!strcmp(entry->d_name, ".") || !strcmp(entry->d_name, "..")) continue;
            snprintf(child, sizeof(child), "%s/%s", path, entry->d_name);
            remove_tree_recursive(child);
        }
        closedir(dir);
    }
    (void)rmdir(path);
}

static void delay_ms(long ms)
{
    struct timespec ts = {ms / 1000, (ms % 1000) * 1000000L};
    while (nanosleep(&ts, &ts) != 0) assert(errno == EINTR);
}

int main(void)
{
    char root[] = "/tmp/c1-ime-bundle-test-XXXXXX";
    char runtime_root[128], exe[PATH_MAX], shared[PATH_MAX], error[256];
    char resolved_exe[PATH_MAX], resolved_shared[PATH_MAX];
    char old_ver[256], old_stage[256], marker[256], current_link[256];
    struct stat st, st_before;

    assert(c1_ime_bundle_embedded());
    assert(strlen(c1_ime_bundle_digest()) == 64U);
    assert(c1_ime_bundle_size() > 0U);

    assert(mkdtemp(root) != NULL);
    snprintf(runtime_root, sizeof(runtime_root), "%s/runtime", root);

    /* Seed stale obsolete version and interrupted staging dir to verify pruning. */
    assert(mkdir(runtime_root, 0755) == 0);
    snprintf(old_ver, sizeof(old_ver), "%s/versions", runtime_root);
    assert(mkdir(old_ver, 0755) == 0);
    snprintf(old_ver, sizeof(old_ver), "%s/versions/0000000000000000", runtime_root);
    assert(mkdir(old_ver, 0755) == 0);
    snprintf(old_stage, sizeof(old_stage), "%s/.stage.99999", runtime_root);
    assert(mkdir(old_stage, 0700) == 0);

    c1_ime_bundle_config cfg = {
        .runtime_root = runtime_root,
        .require_storage_mount = false,
        .require_prebuilt_files = false
    };

    /* 1. Cold extraction + symlink publication + pruning. */
    assert(c1_ime_bundle_prepare(&cfg, exe, sizeof(exe), shared, sizeof(shared), error, sizeof(error)));
    assert(error[0] == '\0');
    assert(stat(exe, &st_before) == 0 && S_ISREG(st_before.st_mode) && (st_before.st_mode & 0777) == 0755);
    assert(stat(shared, &st) == 0 && S_ISDIR(st.st_mode));
    assert(lstat(old_ver, &st) != 0 && errno == ENOENT);
    assert(lstat(old_stage, &st) != 0 && errno == ENOENT);
    assert(c1_ime_bundle_resolve(runtime_root, resolved_exe, sizeof(resolved_exe),
                                 resolved_shared, sizeof(resolved_shared)));
    assert(strcmp(exe, resolved_exe) == 0 && strcmp(shared, resolved_shared) == 0);

    /* 2. Warm fast-path keeps existing extracted inode without re-extracting. */
    assert(c1_ime_bundle_prepare(&cfg, resolved_exe, sizeof(resolved_exe),
                                 resolved_shared, sizeof(resolved_shared), error, sizeof(error)));
    assert(stat(resolved_exe, &st) == 0 && st.st_ino == st_before.st_ino);

    /* 3. Self-healing when extracted binary or marker is damaged. */
    assert(unlink(exe) == 0);
    assert(!c1_ime_bundle_resolve(runtime_root, resolved_exe, sizeof(resolved_exe),
                                  resolved_shared, sizeof(resolved_shared)));
    assert(c1_ime_bundle_prepare(&cfg, resolved_exe, sizeof(resolved_exe),
                                 resolved_shared, sizeof(resolved_shared), error, sizeof(error)));
    assert(stat(resolved_exe, &st) == 0 && S_ISREG(st.st_mode) && (st.st_mode & S_IXUSR));

    snprintf(marker, sizeof(marker), "%s/versions/%.16s/.bundle-sha256",
             runtime_root, c1_ime_bundle_digest());
    {
        int fd = open(marker, O_WRONLY | O_TRUNC);
        assert(fd >= 0);
        assert(write(fd, "corrupted\n", 10) == 10);
        close(fd);
    }
    assert(c1_ime_bundle_prepare(&cfg, resolved_exe, sizeof(resolved_exe),
                                 resolved_shared, sizeof(resolved_shared), error, sizeof(error)));
    assert(stat(resolved_exe, &st) == 0 && S_ISREG(st.st_mode));

    /* 4. Reject tampered current symlink on read-only resolve. */
    snprintf(current_link, sizeof(current_link), "%s/current", runtime_root);
    assert(unlink(current_link) == 0);
    assert(symlink("versions/../escape", current_link) == 0);
    assert(!c1_ime_bundle_resolve(runtime_root, resolved_exe, sizeof(resolved_exe),
                                  resolved_shared, sizeof(resolved_shared)));
    /* Preparing restores the valid current symlink. */
    assert(c1_ime_bundle_prepare(&cfg, resolved_exe, sizeof(resolved_exe),
                                 resolved_shared, sizeof(resolved_shared), error, sizeof(error)));
    assert(c1_ime_bundle_resolve(runtime_root, resolved_exe, sizeof(resolved_exe),
                                 resolved_shared, sizeof(resolved_shared)));

    /* 5. Reject mismatched SHA-256 without overwriting active version. */
    {
        c1_ime_bundle_config bad_cfg = cfg;
        bad_cfg.expected_sha256 = "0000000000000000000000000000000000000000000000000000000000000000";
        assert(!c1_ime_bundle_prepare(&bad_cfg, resolved_exe, sizeof(resolved_exe),
                                      resolved_shared, sizeof(resolved_shared), error, sizeof(error)));
        assert(strstr(error, "SHA-256") != NULL);
    }

    /* 6. Supervisor starts directly from embedded bundle into fresh runtime_root. */
    {
        char svc_root[256], sock[256], user[256];
        c1_input_service service;
        snprintf(svc_root, sizeof(svc_root), "%s/svc-runtime", root);
        snprintf(sock, sizeof(sock), "%s/socket", root);
        snprintf(user, sizeof(user), "%s/user", root);

        c1_input_service_init(&service);
        assert(service.use_embedded_bundle);
        service.runtime_root = svc_root;
        service.socket_path = sock;
        service.user_data_path = user;
        service.prebuilt_only = false;

        assert(c1_input_service_start(&service) == C1_INPUT_SERVICE_RUNNING);
        for (int i = 0; i < 400 && service.pid > 0; ++i) {
            (void)c1_input_service_poll(&service);
            delay_ms(10);
        }
        /* The mock bundled script prints and exits 0 -> proves extract + exec worked. */
        assert(service.pid == -1 && service.state == C1_INPUT_SERVICE_FAILED);
        assert(service.wait_status_valid && WIFEXITED(service.wait_status) &&
               WEXITSTATUS(service.wait_status) == 0);
        assert(c1_ime_bundle_resolve(svc_root, resolved_exe, sizeof(resolved_exe),
                                     resolved_shared, sizeof(resolved_shared)));
    }

    remove_tree_recursive(root);
    puts("ime bundle tests passed: incbin extract, warm cache, self-heal, pruning, integrity, supervisor exec");
    return 0;
}
