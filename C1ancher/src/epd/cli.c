#define _GNU_SOURCE 1

#include "epd/epd.h"

#include <errno.h>
#include <limits.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define C1_EPD_PROTO_REQ_MAGIC "C1E1"
#define C1_EPD_PROTO_RES_MAGIC "C1R1"

enum {
    C1_EPD_OP_STATIC_GRAY32 = 1U,
    C1_EPD_OP_FAST_BW       = 2U,
    C1_EPD_OP_DYN_BEGIN     = 3U,
    C1_EPD_OP_DYN_FRAME     = 4U,
    C1_EPD_OP_DYN_END       = 5U,
    C1_EPD_OP_PING          = 6U,
    C1_EPD_OP_HANDOFF       = 7U
};

static uint16_t le16(const uint8_t *p)
{
    return (uint16_t)((uint16_t)p[0] | ((uint16_t)p[1] << 8));
}

static uint32_t le32(const uint8_t *p)
{
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) |
           ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

static void put_le32(uint8_t *p, uint32_t v)
{
    p[0] = (uint8_t)(v & 0xffU);
    p[1] = (uint8_t)((v >> 8) & 0xffU);
    p[2] = (uint8_t)((v >> 16) & 0xffU);
    p[3] = (uint8_t)((v >> 24) & 0xffU);
}

static int read_exact(int fd, uint8_t *buf, size_t len)
{
    size_t off = 0U;
    while (off < len) {
        ssize_t n = read(fd, buf + off, len - off);
        if (n < 0 && errno == EINTR) continue;
        if (n == 0) return 1; /* EOF */
        if (n < 0) return -1;
        off += (size_t)n;
    }
    return 0;
}

static int write_exact(int fd, const uint8_t *buf, size_t len)
{
    size_t off = 0U;
    while (off < len) {
        ssize_t n = write(fd, buf + off, len - off);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return -1;
        off += (size_t)n;
    }
    return 0;
}

static int send_reply(int fd, int32_t status)
{
    uint8_t res[8];
    memcpy(res, C1_EPD_PROTO_RES_MAGIC, 4U);
    put_le32(res + 4U, (uint32_t)status);
    return write_exact(fd, res, sizeof(res));
}

static int parse_int_arg(const char *s, int *out)
{
    char *end = NULL;
    long v;
    if (s == NULL || s[0] == '\0') return -1;
    errno = 0;
    v = strtol(s, &end, 10);
    if (errno != 0 || end == s || *end != '\0' || v < 0 || v > 1000000) return -1;
    *out = (int)v;
    return 0;
}

static int parse_clear_mode(const char *s, c1_epd_clear_mode *out)
{
    if (strcmp(s, "native") == 0) { *out = C1_EPD_CLEAR_NATIVE; return 0; }
    if (strcmp(s, "fast") == 0)   { *out = C1_EPD_CLEAR_FAST_WHITE; return 0; }
    if (strcmp(s, "none") == 0)   { *out = C1_EPD_CLEAR_NONE; return 0; }
    return -1;
}

static int parse_region(const char *s, c1_epd_region *out)
{
    unsigned x0, y0, x1, y1;
    if (sscanf(s, "%u,%u,%u,%u", &x0, &y0, &x1, &y1) != 4) return -1;
    if (x0 >= x1 || y0 >= y1 || x1 > C1_EPD_WIDTH || y1 > C1_EPD_HEIGHT) return -1;
    out->x0 = (uint16_t)x0;
    out->y0 = (uint16_t)y0;
    out->x1 = (uint16_t)x1;
    out->y1 = (uint16_t)y1;
    return 0;
}

static int cmd_probe(int argc, char **argv)
{
    bool diag = false;
    int i;
    c1_epd_probe_result res;

    for (i = 2; i < argc; ++i) {
        if (strcmp(argv[i], "--diag") == 0) {
            diag = true;
        } else {
            (void)fprintf(stderr, "usage: C1ancher epd probe [--diag]\n");
            return 2;
        }
    }

    (void)c1_epd_hw_probe(&res);
    (void)printf("C1EPD-PROBE 1 supported=%d profile=%s reason=%s\n",
                 res.supported ? 1 : 0,
                 res.profile_name != NULL ? res.profile_name : "none",
                 res.reason);
    if (diag) {
        (void)printf("C1EPD-DIAG mem=%d hash=0x%08x match=%d mux_ok=%d r10=0x%08x r20=0x%08x r30=0x%08x active=%u busy=%d resp_embedded=%d uname=\"%s %s\"\n",
                     res.mem_readable ? 1 : 0,
                     res.observed_hash,
                     res.hash_matched ? 1 : 0,
                     res.mux_ok ? 1 : 0,
                     res.r10, res.r20, res.r30,
                     res.disp_active, res.busy,
                     c1_epd_response_embedded() ? 1 : 0,
                     res.uname_release, res.uname_version);
    }
    return res.supported ? 0 : 1;
}

static int cmd_prepare(int argc, char **argv)
{
    const char *dest_path = NULL;
    bool verify_body = false;
    char prepared_path[PATH_MAX] = "";
    char error[192] = "";
    c1_epd_response_bundle_config cfg;
    int i;

    for (i = 2; i < argc; ++i) {
        if (strcmp(argv[i], "--path") == 0 && i + 1 < argc) {
            dest_path = argv[++i];
        } else if (strcmp(argv[i], "--verify") == 0) {
            verify_body = true;
        } else {
            (void)fprintf(stderr, "usage: C1ancher epd prepare [--path PATH] [--verify]\n");
            return 2;
        }
    }

    memset(&cfg, 0, sizeof(cfg));
    cfg.dest_path = dest_path ? dest_path : C1_EPD_DEFAULT_RESPONSE_PATH;
    cfg.require_storage_mount = dest_path == NULL || strncmp(dest_path, "/storage/", 9U) == 0;
    cfg.force_verify_body = verify_body;

    if (!c1_epd_response_prepare(&cfg, prepared_path, sizeof(prepared_path), error, sizeof(error))) {
        (void)fprintf(stderr, "c1epd: prepare failed: %s\n", error);
        return 1;
    }
    (void)printf("path=%s\ndigest=%s\n", prepared_path, c1_epd_response_digest());
    return 0;
}

static int load_default_response_table(c1_epd_response_map *resp_map, char *error, size_t error_size)
{
    char prepared_path[PATH_MAX] = "";
    c1_epd_response_bundle_config cfg;

    memset(&cfg, 0, sizeof(cfg));
    cfg.dest_path = C1_EPD_DEFAULT_RESPONSE_PATH;
    cfg.require_storage_mount = true;

    if (c1_epd_response_embedded()) {
        if (!c1_epd_response_prepare(&cfg, prepared_path, sizeof(prepared_path), error, error_size)) {
            return -1;
        }
        if (c1_epd_response_load(prepared_path, resp_map, error, error_size) == 0) {
            return 0;
        }
        /* Self-heal if existing file body was corrupted on disk. */
        cfg.force_verify_body = true;
        if (!c1_epd_response_prepare(&cfg, prepared_path, sizeof(prepared_path), error, error_size)) {
            return -1;
        }
        return c1_epd_response_load(prepared_path, resp_map, error, error_size);
    }

    return c1_epd_response_load(C1_EPD_DEFAULT_RESPONSE_PATH, resp_map, error, error_size);
}

static int cmd_static(int argc, char **argv)
{
    int lease_fd = -1;
    c1_epd_clear_mode clear_mode = C1_EPD_CLEAR_NATIVE;
    c1_epd_region region;
    bool has_region = false;
    int i;
    uint8_t *ranks = NULL;
    c1_epd_hw *hw = NULL;
    c1_epd_engine *engine = NULL;
    char error[192] = "";
    int rc = 1;

    for (i = 2; i < argc; ++i) {
        if (strcmp(argv[i], "--lease-fd") == 0 && i + 1 < argc) {
            if (parse_int_arg(argv[++i], &lease_fd) != 0) return 2;
        } else if (strcmp(argv[i], "--clear") == 0 && i + 1 < argc) {
            if (parse_clear_mode(argv[++i], &clear_mode) != 0) return 2;
        } else if (strcmp(argv[i], "--region") == 0 && i + 1 < argc) {
            if (parse_region(argv[++i], &region) != 0) return 2;
            has_region = true;
        } else {
            (void)fprintf(stderr, "usage: C1ancher epd static [--lease-fd N] [--clear native|fast|none] [--region x0,y0,x1,y1]\n");
            return 2;
        }
    }

    ranks = (uint8_t *)malloc(C1_EPD_PIXELS);
    engine = (c1_epd_engine *)malloc(sizeof(*engine));
    if (ranks == NULL || engine == NULL) goto done;

    if (read_exact(STDIN_FILENO, ranks, C1_EPD_PIXELS) != 0) {
        (void)fprintf(stderr, "c1epd: expected %u raw gray32 bytes on stdin\n", (unsigned)C1_EPD_PIXELS);
        goto done;
    }

    hw = c1_epd_hw_open(lease_fd, error, sizeof(error));
    if (hw == NULL) {
        (void)fprintf(stderr, "c1epd: %s\n", error);
        goto done;
    }

    c1_epd_engine_init(engine, c1_epd_hw_bus(hw));
    if (c1_epd_render_static_gray32(engine, ranks, clear_mode, has_region ? &region : NULL) == 0) {
        rc = 0;
    } else {
        (void)fprintf(stderr, "c1epd: static gray32 render failed\n");
    }

done:
    if (hw != NULL && c1_epd_hw_close(hw) != 0) rc = 1;
    free(engine);
    free(ranks);
    return rc;
}

static int cmd_session(int argc, char **argv)
{
    int lease_fd = -1;
    int idle_timeout_ms = 2000;
    const char *response_path = NULL;
    c1_epd_response_map resp_map;
    c1_epd_hw *hw = NULL;
    c1_epd_engine *engine = NULL;
    uint8_t *payload = NULL;
    char error[192] = "";
    int i;
    int rc = 1;

    memset(&resp_map, 0, sizeof(resp_map));
    for (i = 2; i < argc; ++i) {
        if (strcmp(argv[i], "--lease-fd") == 0 && i + 1 < argc) {
            if (parse_int_arg(argv[++i], &lease_fd) != 0) return 2;
        } else if (strcmp(argv[i], "--response-table") == 0 && i + 1 < argc) {
            response_path = argv[++i];
        } else if (strcmp(argv[i], "--idle-timeout-ms") == 0 && i + 1 < argc) {
            if (parse_int_arg(argv[++i], &idle_timeout_ms) != 0 || idle_timeout_ms < 200) return 2;
        } else {
            (void)fprintf(stderr, "usage: C1ancher epd session [--lease-fd N] [--response-table PATH] [--idle-timeout-ms MS]\n");
            return 2;
        }
    }

    if (response_path != NULL) {
        if (c1_epd_response_load(response_path, &resp_map, error, sizeof(error)) != 0) {
            if (strcmp(response_path, C1_EPD_DEFAULT_RESPONSE_PATH) != 0 ||
                !c1_epd_response_embedded() ||
                load_default_response_table(&resp_map, error, sizeof(error)) != 0) {
                (void)fprintf(stderr, "c1epd: %s\n", error);
                goto done;
            }
        }
    }

    payload = (uint8_t *)malloc(C1_EPD_PIXELS + 16U);
    engine = (c1_epd_engine *)malloc(sizeof(*engine));
    if (payload == NULL || engine == NULL) goto done;

    hw = c1_epd_hw_open(lease_fd, error, sizeof(error));
    if (hw == NULL) {
        (void)fprintf(stderr, "c1epd: %s\n", error);
        goto done;
    }
    c1_epd_engine_init(engine, c1_epd_hw_bus(hw));

    rc = 0;
    for (;;) {
        uint8_t hdr[16];
        uint16_t op, flags;
        uint32_t arg0, payload_len;
        int rr;
        int32_t reply_status = 0;

        /* Poll stdin so watchdog heartbeats stay alive while idle AND so
         * active dynamic HV sessions auto-power-off if stalled > idle_timeout_ms. */
        {
            int elapsed_idle = 0;
            for (;;) {
                struct pollfd pfd;
                int pr;
                int step = engine->dynamic_active ? 200 : 1000;
                pfd.fd = STDIN_FILENO;
                pfd.events = POLLIN | POLLHUP;
                pfd.revents = 0;
                c1_epd_hw_heartbeat(hw);
                pr = poll(&pfd, 1U, step);
                if (pr < 0 && errno == EINTR) continue;
                if (pr < 0) { rc = 1; goto done; }
                if (pr > 0) break;
                if (engine->dynamic_active) {
                    elapsed_idle += step;
                    if (elapsed_idle >= idle_timeout_ms) {
                        (void)c1_epd_dynamic_end(engine);
                        elapsed_idle = 0;
                    }
                }
            }
        }

        rr = read_exact(STDIN_FILENO, hdr, sizeof(hdr));
        if (rr == 1) break; /* clean EOF */
        if (rr != 0 || memcmp(hdr, C1_EPD_PROTO_REQ_MAGIC, 4U) != 0) {
            rc = 1;
            break;
        }
        op = le16(hdr + 4U);
        flags = le16(hdr + 6U);
        arg0 = le32(hdr + 8U);
        payload_len = le32(hdr + 12U);
        if (payload_len > C1_EPD_PIXELS + 16U) {
            (void)send_reply(STDOUT_FILENO, -EINVAL);
            rc = 1;
            break;
        }
        if (payload_len > 0U && read_exact(STDIN_FILENO, payload, payload_len) != 0) {
            rc = 1;
            break;
        }

        switch (op) {
        case C1_EPD_OP_PING:
            reply_status = 0;
            break;
        case C1_EPD_OP_STATIC_GRAY32: {
            c1_epd_clear_mode cm = (c1_epd_clear_mode)(flags & 3U);
            bool has_region = (flags & 4U) != 0U;
            c1_epd_region reg;
            size_t expected = C1_EPD_PIXELS + (has_region ? 8U : 0U);
            if (cm > C1_EPD_CLEAR_NONE || payload_len != expected) {
                reply_status = -EINVAL;
            } else {
                if (engine->dynamic_active) {
                    (void)c1_epd_dynamic_end(engine);
                }
                if (has_region) {
                    reg.x0 = le16(payload + C1_EPD_PIXELS);
                    reg.y0 = le16(payload + C1_EPD_PIXELS + 2U);
                    reg.x1 = le16(payload + C1_EPD_PIXELS + 4U);
                    reg.y1 = le16(payload + C1_EPD_PIXELS + 6U);
                }
                reply_status = (c1_epd_render_static_gray32(
                                    engine, payload, cm, has_region ? &reg : NULL) == 0)
                                   ? 0 : -EIO;
            }
            break;
        }
        case C1_EPD_OP_FAST_BW:
            if (payload_len != C1_EPD_FRAME_BYTES) {
                reply_status = -EINVAL;
            } else {
                if (engine->dynamic_active) {
                    (void)c1_epd_dynamic_end(engine);
                }
                reply_status = (c1_epd_render_fast_bw(engine, payload, (flags & 1U) != 0U) == 0)
                                   ? 0 : -EIO;
            }
            break;
        case C1_EPD_OP_DYN_BEGIN:
            if (payload_len != 0U) {
                reply_status = -EINVAL;
            } else {
                if (resp_map.table == NULL && response_path == NULL) {
                    (void)load_default_response_table(&resp_map, error, sizeof(error));
                }
                if (resp_map.table == NULL) {
                    reply_status = -EINVAL;
                } else {
                    reply_status = (c1_epd_dynamic_begin(engine, resp_map.table, (flags & 1U) != 0U) == 0)
                                       ? 0 : -EIO;
                }
            }
            break;
        case C1_EPD_OP_DYN_FRAME:
            if (!engine->dynamic_active || payload_len != C1_EPD_PIXELS) {
                reply_status = -EINVAL;
            } else {
                uint64_t due = (arg0 > 0U) ? (engine->dynamic_start_us + (uint64_t)arg0) : 0ULL;
                reply_status = (c1_epd_dynamic_step(engine, payload, due) == 0) ? 0 : -EIO;
            }
            break;
        case C1_EPD_OP_DYN_END:
            reply_status = (c1_epd_dynamic_end(engine) == 0) ? 0 : -EIO;
            break;
        case C1_EPD_OP_HANDOFF:
            if (engine->dynamic_active) {
                (void)c1_epd_dynamic_end(engine);
            }
            (void)send_reply(STDOUT_FILENO, 0);
            goto done;
        default:
            reply_status = -ENOSYS;
            break;
        }

        if (send_reply(STDOUT_FILENO, reply_status) != 0) {
            rc = 1;
            break;
        }
    }

done:
    if (engine != NULL && engine->dynamic_active) {
        (void)c1_epd_dynamic_end(engine);
    }
    if (hw != NULL && c1_epd_hw_close(hw) != 0) rc = 1;
    c1_epd_response_unload(&resp_map);
    free(engine);
    free(payload);
    return rc;
}

int c1_epd_cli_main(int argc, char **argv)
{
    if (argc < 2) {
        (void)fprintf(stderr, "usage: C1ancher epd probe|prepare|static|session [options]\n");
        return 2;
    }
    if (strcmp(argv[1], "probe") == 0) return cmd_probe(argc, argv);
    if (strcmp(argv[1], "prepare") == 0) return cmd_prepare(argc, argv);
    if (strcmp(argv[1], "static") == 0) return cmd_static(argc, argv);
    if (strcmp(argv[1], "session") == 0) return cmd_session(argc, argv);
    (void)fprintf(stderr, "usage: C1ancher epd probe|prepare|static|session [options]\n");
    return 2;
}
