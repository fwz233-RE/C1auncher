#define _POSIX_C_SOURCE 200809L

#include "ime/ime_cli.h"
#include "ime/ime_bundle.h"
#include "services/input_service.h"
#include "c1_ime_client.h"

#include <errno.h>
#include <limits.h>
#include <poll.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

static void print_usage(void)
{
    fprintf(stderr,
            "usage:\n"
            "  C1ancher ime status [--socket PATH] [--runtime-root DIR]\n"
            "  C1ancher ime prepare [--runtime-root DIR]\n"
            "  C1ancher ime service [--socket PATH] [--user-data DIR] [--runtime-root DIR]\n");
}

static bool resolve_runtime_for_cli(const char *runtime_root,
                                    char *exe_path, size_t exe_size,
                                    char *shared_path, size_t shared_size,
                                    char *error, size_t error_size)
{
    if (c1_ime_bundle_embedded()) {
        c1_ime_bundle_config cfg = {
            .runtime_root = runtime_root ? runtime_root : C1_IME_RUNTIME_ROOT,
            .require_storage_mount = runtime_root == NULL ||
                                     strncmp(runtime_root, "/storage/", 9U) == 0,
            .require_prebuilt_files = true
        };
        if (c1_ime_bundle_prepare(&cfg, exe_path, exe_size, shared_path, shared_size,
                                  error, error_size)) {
            return true;
        }
    }
    if (c1_ime_bundle_resolve(runtime_root ? runtime_root : C1_IME_RUNTIME_ROOT,
                              exe_path, exe_size, shared_path, shared_size)) {
        return true;
    }
    if (c1_input_service_package_paths(C1_INPUT_SERVICE_PACKAGE_ROOT,
                                       exe_path, exe_size, shared_path, shared_size)) {
        return true;
    }
    if (error && error_size > 0U && error[0] == '\0') {
        snprintf(error, error_size, "IME runtime unavailable");
    }
    return false;
}

static int cmd_status(int argc, char **argv)
{
    const char *socket_path = C1_IME_DEFAULT_SOCKET;
    const char *runtime_root = C1_IME_RUNTIME_ROOT;
    char exe[PATH_MAX] = "", shared[PATH_MAX] = "";
    struct c1_ime_client client = C1_IME_CLIENT_INIT;
    bool ready = false;
    const char *socket_state = "offline";

    for (int i = 2; i < argc; ++i) {
        if (strcmp(argv[i], "--socket") == 0 && i + 1 < argc) {
            socket_path = argv[++i];
        } else if (strcmp(argv[i], "--runtime-root") == 0 && i + 1 < argc) {
            runtime_root = argv[++i];
        } else {
            print_usage();
            return 2;
        }
    }

    bool prepared = c1_ime_bundle_resolve(runtime_root, exe, sizeof(exe), shared, sizeof(shared)) ||
                    c1_input_service_package_paths(C1_INPUT_SERVICE_PACKAGE_ROOT,
                                                   exe, sizeof(exe), shared, sizeof(shared));

    if (c1_ime_connect(&client, socket_path) == 0) {
        struct c1_ime_request req = {C1_IME_OP_STATUS, 0U, 0U, 0U};
        struct c1_ime_response res;
        if (c1_ime_send(&client, &req) == 1) {
            struct pollfd pfd = {c1_ime_client_fd(&client), POLLIN, 0};
            int rc = poll(&pfd, 1U, 2000);
            if (rc == 1 && c1_ime_receive(&client, &res) == 1 && (res.flags & C1_IME_READY)) {
                ready = true;
                socket_state = "ready";
            } else if (rc == 1) {
                /* Single-focus service closes a second concurrent client. */
                socket_state = "busy";
            } else {
                socket_state = "starting";
            }
        }
        c1_ime_close(&client);
    }

    printf("embedded=%d digest=%s prepared=%d socket=%s state=%s\n",
           c1_ime_bundle_embedded() ? 1 : 0,
           c1_ime_bundle_digest(),
           prepared ? 1 : 0,
           socket_path,
           socket_state);
    return ready || strcmp(socket_state, "busy") == 0 ? 0 : 1;
}

static int cmd_prepare(int argc, char **argv)
{
    const char *runtime_root = NULL;
    char exe[PATH_MAX], shared[PATH_MAX], error[256] = "";

    for (int i = 2; i < argc; ++i) {
        if (strcmp(argv[i], "--runtime-root") == 0 && i + 1 < argc) {
            runtime_root = argv[++i];
        } else {
            print_usage();
            return 2;
        }
    }
    if (!resolve_runtime_for_cli(runtime_root, exe, sizeof(exe), shared, sizeof(shared),
                                 error, sizeof(error))) {
        fprintf(stderr, "C1ancher ime prepare failed: %s\n", error);
        return 1;
    }
    printf("exe=%s\nshared_data=%s\n", exe, shared);
    return 0;
}

static int cmd_service(int argc, char **argv)
{
    const char *socket_path = C1_IME_DEFAULT_SOCKET;
    const char *user_data = C1_INPUT_SERVICE_DEFAULT_USER_DATA;
    const char *runtime_root = NULL;
    char exe[PATH_MAX], shared[PATH_MAX], error[256] = "";

    for (int i = 2; i < argc; ++i) {
        if (strcmp(argv[i], "--socket") == 0 && i + 1 < argc) {
            socket_path = argv[++i];
        } else if (strcmp(argv[i], "--user-data") == 0 && i + 1 < argc) {
            user_data = argv[++i];
        } else if (strcmp(argv[i], "--runtime-root") == 0 && i + 1 < argc) {
            runtime_root = argv[++i];
        } else {
            print_usage();
            return 2;
        }
    }
    if (!resolve_runtime_for_cli(runtime_root, exe, sizeof(exe), shared, sizeof(shared),
                                 error, sizeof(error))) {
        fprintf(stderr, "C1ancher ime service failed: %s\n", error);
        return 1;
    }
    execl(exe, exe,
          "--prebuilt-only",
          "--socket", socket_path,
          "--shared-data", shared,
          "--user-data", user_data,
          (char *)NULL);
    fprintf(stderr, "C1ancher ime service exec %s failed: %s\n", exe, strerror(errno));
    return 127;
}

int c1_ime_cli_main(int argc, char **argv)
{
    if (argc < 2) {
        print_usage();
        return 2;
    }
    if (strcmp(argv[1], "status") == 0) return cmd_status(argc, argv);
    if (strcmp(argv[1], "prepare") == 0) return cmd_prepare(argc, argv);
    if (strcmp(argv[1], "service") == 0) return cmd_service(argc, argv);
    print_usage();
    return 2;
}
