/*
 * C1-Slim e0266a128 unified EPD rendering engine (pure bus layer).
 * Static 32-level grayscale waveform derived from c1slim-grayscale (MIT / kuslota/InkBoy).
 */
#include "epd/epd.h"

#include <string.h>

static const uint8_t k_phase_a[31] = {
    1,1,1,1,1,1,1,1,1,1,1,1,2,2,2,2,2,2,2,2,2,2,2,2,2,2,3,4,5,8,10
};

static const uint8_t k_vsh[31] = {
    56,16,17,17,17,18,19,19,20,21,21,23,24,26,28,30,32,34,37,41,44,49,53,57,61,66,69,72,74,75,76
};

static const uint16_t k_rankq[32] = {
    0,132,264,396,528,660,792,924,1057,1189,1321,1453,1585,1717,1849,1981,
    2114,2246,2378,2510,2642,2774,2906,3038,3171,3303,3435,3567,3699,3831,3963,4096
};

static int bus_reg(const c1_epd_bus *b, uint8_t cmd, const uint8_t *data, size_t len)
{
    return b->write(b->ctx, cmd, data, len);
}

#define EPD_REG(b, cmd, ...)                                                     \
    do {                                                                         \
        const uint8_t _d[] = {__VA_ARGS__};                                      \
        if (bus_reg((b), (cmd), _d, sizeof(_d)) != 0) return -1;                 \
    } while (0)

static void notify_power(c1_epd_engine *e, int touched, int hv_on, int asleep)
{
    e->hv_on = hv_on != 0;
    e->awake = asleep == 0;
    if (e->bus != NULL && e->bus->on_power_state != NULL) {
        e->bus->on_power_state(e->bus->ctx, touched, hv_on, asleep);
    }
}

static void pulse_heartbeat(const c1_epd_bus *b)
{
    if (b->heartbeat != NULL) {
        b->heartbeat(b->ctx);
    }
}

static int check_abort(const c1_epd_bus *b)
{
    return (b->should_abort != NULL && b->should_abort(b->ctx) != 0) ? 1 : 0;
}

static int wait_idle(const c1_epd_bus *b, uint32_t timeout_us, int edge)
{
    uint64_t start = b->time_us(b->ctx);
    int seen = 0;

    if (!edge) {
        b->sleep_us(b->ctx, 2000U);
    }
    for (;;) {
        int high = b->busy(b->ctx);
        uint64_t elapsed;
        if (high < 0) return -1;
        if (high) seen = 1;
        if (!high && (!edge || seen)) return 0;
        elapsed = b->time_us(b->ctx) - start;
        if (elapsed >= (uint64_t)timeout_us || (edge && !seen && elapsed >= 400000ULL)) {
            return -1;
        }
        pulse_heartbeat(b);
        b->sleep_us(b->ctx, edge ? 50U : 2000U);
    }
}

static int finish_pending(c1_epd_engine *e)
{
    const c1_epd_bus *b = e->bus;
    if (e->pending_start_us == 0ULL) return 0;
    for (;;) {
        int high = b->busy(b->ctx);
        if (high < 0) return -1;
        if (!high) {
            e->pending_start_us = 0ULL;
            return 0;
        }
        if (b->time_us(b->ctx) - e->pending_start_us > 5000000ULL) return -1;
        pulse_heartbeat(b);
        b->sleep_us(b->ctx, 50U);
    }
}

static int start_pending(c1_epd_engine *e)
{
    const c1_epd_bus *b = e->bus;
    uint64_t t;
    if (e->pending_start_us != 0ULL || b->busy(b->ctx) != 0) return -1;
    EPD_REG(b, 0x45, 0x00, 0x00, 0x27, 0x01);
    EPD_REG(b, 0x22, 0x0c);
    if (bus_reg(b, 0x20, NULL, 0U) != 0) return -1;
    t = b->time_us(b->ctx);
    for (;;) {
        int high = b->busy(b->ctx);
        if (high < 0) return -1;
        if (high) {
            e->pending_start_us = t;
            return 0;
        }
        if (b->time_us(b->ctx) - t > 400000ULL) return -1;
        pulse_heartbeat(b);
        b->sleep_us(b->ctx, 50U);
    }
}

static int panel_update(const c1_epd_bus *b, uint8_t control, int edge, uint32_t timeout_us)
{
    if (edge && b->busy(b->ctx) != 0) return -1;
    EPD_REG(b, 0x45, 0x00, 0x00, 0x27, 0x01);
    EPD_REG(b, 0x22, control);
    if (bus_reg(b, 0x20, NULL, 0U) != 0) return -1;
    return wait_idle(b, timeout_us, edge);
}

static int set_full_window(const c1_epd_bus *b)
{
    EPD_REG(b, 0x44, 0x12, 0x00);
    EPD_REG(b, 0x45, 0x00, 0x00, 0x27, 0x01);
    EPD_REG(b, 0x4e, 0x12);
    EPD_REG(b, 0x4f, 0x00, 0x00);
    return 0;
}

static int write_plane_dirty(c1_epd_engine *e, uint8_t command, const uint8_t *data)
{
    const c1_epd_bus *b = e->bus;
    unsigned bank = (command == 0x26U) ? 1U : 0U;
    uint8_t changed[C1_EPD_WIDTH];
    uint8_t packet[C1_EPD_FRAME_BYTES];
    unsigned x;

    memset(changed, 0, sizeof(changed));
    for (x = 0U; x < C1_EPD_WIDTH; ++x) {
        unsigned y;
        if (!e->cache_valid[bank]) {
            changed[x] = 1U;
            continue;
        }
        for (y = 0U; y < C1_EPD_HEIGHT / 8U; ++y) {
            size_t idx = (size_t)y * C1_EPD_WIDTH + x;
            if (data[idx] != e->plane_cache[bank][idx]) {
                changed[x] = 1U;
                break;
            }
        }
    }

    x = 0U;
    while (x < C1_EPD_WIDTH) {
        unsigned lo, hi, last, n = 0U, y, c;
        while (x < C1_EPD_WIDTH && !changed[x]) ++x;
        if (x == C1_EPD_WIDTH) break;
        lo = x;
        hi = x;
        last = x;
        for (++x; x < C1_EPD_WIDTH; ++x) {
            if (changed[x]) {
                last = x;
                hi = x;
            } else if (x - last > 8U) {
                break;
            }
        }
        for (y = 0U; y < C1_EPD_HEIGHT / 8U; ++y) {
            for (c = lo; c <= hi; ++c) {
                packet[n++] = data[(size_t)y * C1_EPD_WIDTH + c];
            }
        }
        EPD_REG(b, 0x45, (uint8_t)(lo & 0xffU), (uint8_t)(lo >> 8),
                (uint8_t)(hi & 0xffU), (uint8_t)(hi >> 8));
        EPD_REG(b, 0x4e, 0x12);
        EPD_REG(b, 0x4f, (uint8_t)(lo & 0xffU), (uint8_t)(lo >> 8));
        if (bus_reg(b, command, packet, n) != 0) return -1;
    }

    memcpy(e->plane_cache[bank], data, C1_EPD_FRAME_BYTES);
    e->cache_valid[bank] = true;
    return 0;
}

static int load_static_lut(const c1_epd_bus *b, uint8_t phase_len)
{
    uint8_t data[153];
    memset(data, 0, sizeof(data));
    data[13] = 0x80;
    data[25] = 0x40;
    data[67] = phase_len;
    memset(data + 144, 0x22, 6U);
    data[144] = 0x27;
    return bus_reg(b, 0x32, data, sizeof(data));
}

static int load_dynamic_lut(const c1_epd_bus *b, int primary)
{
    uint8_t data[153];
    memset(data, 0, sizeof(data));
    data[13] = 0xa0;
    data[25] = 0x50;
    data[37] = primary ? 0x80 : 0x40;
    data[67] = 1;
    data[68] = 1;
    memset(data + 144, 0x22, 6U);
    data[144] = 0x27;
    return bus_reg(b, 0x32, data, sizeof(data));
}

static int wake_panel(c1_epd_engine *e)
{
    const c1_epd_bus *b = e->bus;
    notify_power(e, 1, 0, 0);
    e->cache_valid[0] = false;
    e->cache_valid[1] = false;
    b->reset(b->ctx);
    if (bus_reg(b, 0x12, NULL, 0U) != 0) return -1;
    b->sleep_us(b->ctx, 10000U);
    if (wait_idle(b, 5000000U, 0) != 0) return -1;
    EPD_REG(b, 0x01, 0x27, 0x01, 0x00);
    EPD_REG(b, 0x11, 0x06);
    if (set_full_window(b) != 0) return -1;
    EPD_REG(b, 0x3c, 0x05);
    EPD_REG(b, 0x21, 0x88, 0x80);
    EPD_REG(b, 0x18, 0x80);
    EPD_REG(b, 0x2c, 0x00);
    EPD_REG(b, 0x3c, 0x05);
    return 0;
}

static int power_on_dynamic(c1_epd_engine *e)
{
    const c1_epd_bus *b = e->bus;
    uint8_t zero[C1_EPD_FRAME_BYTES];
    memset(zero, 0, sizeof(zero));
    e->cache_valid[0] = false;
    e->cache_valid[1] = false;
    EPD_REG(b, 0x21, 0x00, 0x80);
    EPD_REG(b, 0x74, 0x54);
    EPD_REG(b, 0x7e, 0x3b);
    EPD_REG(b, 0x2c, 0x00);
    EPD_REG(b, 0x03, 0x15);
    EPD_REG(b, 0x04, 0x41, 0x41, 0x32);
    EPD_REG(b, 0x3a, 0x00);
    EPD_REG(b, 0x3b, 0x04);
    EPD_REG(b, 0x11, 0x06);
    if (set_full_window(b) != 0) return -1;
    EPD_REG(b, 0x37, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);
    EPD_REG(b, 0x3c, 0x80);
    EPD_REG(b, 0x18, 0x80);
    EPD_REG(b, 0x3f, 0x02);
    if (load_dynamic_lut(b, 1) != 0) return -1;
    if (write_plane_dirty(e, 0x24, zero) != 0 ||
        write_plane_dirty(e, 0x26, zero) != 0) return -1;
    notify_power(e, 1, 1, 0);
    if (panel_update(b, 0xc0, 1, 5000000U) != 0) return -1;
    return 0;
}

static int fast_clear_white(c1_epd_engine *e, const c1_epd_region *region)
{
    const c1_epd_bus *b = e->bus;
    uint8_t zero[C1_EPD_FRAME_BYTES];
    uint8_t white[C1_EPD_FRAME_BYTES];
    unsigned k;

    memset(zero, 0, sizeof(zero));
    if (region != NULL) {
        unsigned y, x;
        memset(white, 0, sizeof(white));
        for (y = region->y0; y < region->y1 && y < C1_EPD_HEIGHT; ++y) {
            for (x = region->x0; x < region->x1 && x < C1_EPD_WIDTH; ++x) {
                white[(size_t)(y / 8U) * C1_EPD_WIDTH + x] |= (uint8_t)(1U << (7U - (y % 8U)));
            }
        }
    } else {
        memset(white, 0xff, sizeof(white));
    }

    if (load_dynamic_lut(b, 1) != 0 ||
        write_plane_dirty(e, 0x24, white) != 0 ||
        write_plane_dirty(e, 0x26, zero) != 0) {
        return -1;
    }
    for (k = 0U; k < 12U; ++k) {
        if (check_abort(b)) return -2;
        if (panel_update(b, 0x0c, 1, 5000000U) != 0) return -1;
    }
    if (write_plane_dirty(e, 0x24, zero) != 0 ||
        write_plane_dirty(e, 0x26, zero) != 0 ||
        panel_update(b, 0x0c, 1, 5000000U) != 0) {
        return -1;
    }
    return 0;
}

static int power_off_and_sleep(c1_epd_engine *e)
{
    const c1_epd_bus *b = e->bus;
    uint8_t zero[C1_EPD_FRAME_BYTES];
    memset(zero, 0, sizeof(zero));
    if (finish_pending(e) != 0) return -1;
    if (e->hv_on) {
        if (write_plane_dirty(e, 0x26, zero) != 0) return -1;
        EPD_REG(b, 0x3c, 0x80);
        if (panel_update(b, 0x03, 1, 5000000U) != 0) return -1;
        notify_power(e, 1, 0, 0);
    }
    EPD_REG(b, 0x10, 0x01);
    notify_power(e, 1, 0, 1);
    e->cache_valid[0] = false;
    e->cache_valid[1] = false;
    return 0;
}

void c1_epd_engine_init(c1_epd_engine *engine, const c1_epd_bus *bus)
{
    if (engine == NULL) return;
    memset(engine, 0, sizeof(*engine));
    engine->bus = bus;
}

static int validate_ranks(const uint8_t *ranks, const c1_epd_region *region, unsigned *last_out)
{
    unsigned last = 0U;
    unsigned x0 = 0U, y0 = 0U, x1 = C1_EPD_WIDTH, y1 = C1_EPD_HEIGHT;
    unsigned y, x;

    if (ranks == NULL) return -1;
    if (region != NULL) {
        if (region->x0 >= region->x1 || region->y0 >= region->y1 ||
            region->x1 > C1_EPD_WIDTH || region->y1 > C1_EPD_HEIGHT) {
            return -1;
        }
        x0 = region->x0;
        y0 = region->y0;
        x1 = region->x1;
        y1 = region->y1;
    }
    for (y = y0; y < y1; ++y) {
        for (x = x0; x < x1; ++x) {
            uint8_t r = ranks[(size_t)y * C1_EPD_WIDTH + x];
            if (r > 31U) return -1;
            if (r > last) last = r;
        }
    }
    *last_out = last;
    return 0;
}

int c1_epd_render_static_gray32(c1_epd_engine *engine,
                                const uint8_t *ranks,
                                c1_epd_clear_mode clear_mode,
                                const c1_epd_region *region)
{
    const c1_epd_bus *b;
    uint8_t zero[C1_EPD_FRAME_BYTES];
    uint8_t mask[C1_EPD_FRAME_BYTES];
    unsigned last = 0U;
    unsigned stage;
    unsigned x0 = 0U, y0 = 0U, x1 = C1_EPD_WIDTH, y1 = C1_EPD_HEIGHT;
    int rc = 0;

    if (engine == NULL || engine->bus == NULL || engine->dynamic_active) return -1;
    b = engine->bus;
    if (b->write == NULL || b->reset == NULL || b->busy == NULL ||
        b->time_us == NULL || b->sleep_us == NULL) {
        return -1;
    }
    if (validate_ranks(ranks, region, &last) != 0) return -1;
    if (region != NULL) {
        x0 = region->x0;
        y0 = region->y0;
        x1 = region->x1;
        y1 = region->y1;
    }

    memset(zero, 0, sizeof(zero));
    if (wake_panel(engine) != 0) return -1;

    if (clear_mode == C1_EPD_CLEAR_NATIVE) {
        if (write_plane_dirty(engine, 0x24, zero) != 0 ||
            write_plane_dirty(engine, 0x26, zero) != 0 ||
            panel_update(b, 0xf7, 0, 10000000U) != 0) {
            rc = -1;
            goto cleanup;
        }
        engine->cache_valid[0] = false;
        engine->cache_valid[1] = false;
        EPD_REG(b, 0x21, 0x00, 0x80);
        EPD_REG(b, 0x74, 0x54);
        EPD_REG(b, 0x7e, 0x3b);
        EPD_REG(b, 0x2c, 0x00);
        EPD_REG(b, 0x03, 0x15);
        EPD_REG(b, 0x04, k_vsh[0], 0xa8, 0x32);
        EPD_REG(b, 0x3a, 0x00);
        EPD_REG(b, 0x3b, 0x04);
        EPD_REG(b, 0x11, 0x06);
        if (set_full_window(b) != 0) { rc = -1; goto cleanup; }
        EPD_REG(b, 0x37, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);
        EPD_REG(b, 0x3c, 0x80);
        EPD_REG(b, 0x18, 0x80);
        if (load_static_lut(b, 1U) != 0) { rc = -1; goto cleanup; }
        EPD_REG(b, 0x3f, 0x02);
        if (write_plane_dirty(engine, 0x24, zero) != 0 ||
            write_plane_dirty(engine, 0x26, zero) != 0) {
            rc = -1;
            goto cleanup;
        }
        notify_power(engine, 1, 1, 0);
        if (panel_update(b, 0xc0, 1, 5000000U) != 0) { rc = -1; goto cleanup; }
    } else {
        if (power_on_dynamic(engine) != 0) { rc = -1; goto cleanup; }
        if (clear_mode == C1_EPD_CLEAR_FAST_WHITE) {
            rc = fast_clear_white(engine, region);
            if (rc != 0) goto cleanup;
        }
        engine->cache_valid[0] = false;
        engine->cache_valid[1] = false;
        EPD_REG(b, 0x04, k_vsh[0], 0xa8, 0x32);
        EPD_REG(b, 0x11, 0x06);
        if (set_full_window(b) != 0 ||
            load_static_lut(b, 1U) != 0 ||
            write_plane_dirty(engine, 0x24, zero) != 0 ||
            write_plane_dirty(engine, 0x26, zero) != 0) {
            rc = -1;
            goto cleanup;
        }
    }

    for (stage = 0U; stage < last; ++stage) {
        unsigned y, x;
        if (check_abort(b)) {
            rc = -2;
            goto cleanup;
        }
        EPD_REG(b, 0x04, k_vsh[stage], 0xa8, 0x32);
        memset(mask, 0, sizeof(mask));
        for (y = y0; y < y1; ++y) {
            for (x = x0; x < x1; ++x) {
                if (ranks[(size_t)y * C1_EPD_WIDTH + x] > stage) {
                    mask[(size_t)(y / 8U) * C1_EPD_WIDTH + x] |= (uint8_t)(1U << (7U - (y % 8U)));
                }
            }
        }
        if (load_static_lut(b, k_phase_a[stage]) != 0 ||
            write_plane_dirty(engine, 0x26, mask) != 0 ||
            panel_update(b, 0x0c, 1, 5000000U) != 0) {
            rc = -1;
            goto cleanup;
        }
    }

cleanup:
    if (power_off_and_sleep(engine) != 0 && rc == 0) {
        rc = -1;
    }
    engine->ui_valid = false;
    return rc;
}

int c1_epd_render_fast_bw(c1_epd_engine *engine,
                          const uint8_t *frame,
                          bool force_initial_white)
{
    const c1_epd_bus *b;
    uint8_t zero[C1_EPD_FRAME_BYTES];
    uint8_t black[C1_EPD_FRAME_BYTES];
    uint8_t white[C1_EPD_FRAME_BYTES];
    unsigned i;
    int k;
    int rc = 0;

    if (engine == NULL || engine->bus == NULL || frame == NULL || engine->dynamic_active) {
        return -1;
    }
    b = engine->bus;
    if (!force_initial_white && engine->ui_valid &&
        memcmp(engine->ui_last, frame, C1_EPD_FRAME_BYTES) == 0) {
        return 0;
    }

    memset(zero, 0, sizeof(zero));
    if (wake_panel(engine) != 0 || power_on_dynamic(engine) != 0) {
        rc = -1;
        goto cleanup;
    }

    if (force_initial_white || !engine->ui_valid) {
        memset(white, 0xff, sizeof(white));
        if (write_plane_dirty(engine, 0x24, white) != 0 ||
            write_plane_dirty(engine, 0x26, zero) != 0) {
            rc = -1;
            goto cleanup;
        }
        for (k = 0; k < 12; ++k) {
            if (panel_update(b, 0x0c, 1, 5000000U) != 0) { rc = -1; goto cleanup; }
        }
        memset(engine->ui_last, 0, sizeof(engine->ui_last));
    }

    for (i = 0U; i < C1_EPD_FRAME_BYTES; ++i) {
        black[i] = (uint8_t)(frame[i] & (uint8_t)(~engine->ui_last[i]));
        white[i] = (uint8_t)(engine->ui_last[i] & (uint8_t)(~frame[i]));
    }
    if (write_plane_dirty(engine, 0x24, white) != 0 ||
        write_plane_dirty(engine, 0x26, black) != 0) {
        rc = -1;
        goto cleanup;
    }
    for (k = 0; k < 20; ++k) {
        if (k == 12 && write_plane_dirty(engine, 0x24, zero) != 0) {
            rc = -1;
            goto cleanup;
        }
        if (panel_update(b, 0x0c, 1, 5000000U) != 0) { rc = -1; goto cleanup; }
    }
    if (write_plane_dirty(engine, 0x24, zero) != 0 ||
        write_plane_dirty(engine, 0x26, zero) != 0 ||
        panel_update(b, 0x0c, 1, 5000000U) != 0) {
        rc = -1;
        goto cleanup;
    }

    memcpy(engine->ui_last, frame, C1_EPD_FRAME_BYTES);
    engine->ui_valid = true;

cleanup:
    if (power_off_and_sleep(engine) != 0 && rc == 0) {
        rc = -1;
    }
    return rc;
}

int c1_epd_dynamic_begin(c1_epd_engine *engine,
                         const uint16_t *response_table,
                         bool native_clear)
{
    const c1_epd_bus *b;
    uint8_t zero[C1_EPD_FRAME_BYTES];

    if (engine == NULL || engine->bus == NULL || response_table == NULL) return -1;
    b = engine->bus;
    memset(zero, 0, sizeof(zero));

    if (engine->dynamic_active) {
        if (c1_epd_dynamic_end(engine) != 0) return -1;
    }
    if (wake_panel(engine) != 0) return -1;
    if (native_clear) {
        if (write_plane_dirty(engine, 0x24, zero) != 0 ||
            write_plane_dirty(engine, 0x26, zero) != 0 ||
            panel_update(b, 0xf7, 0, 10000000U) != 0) {
            (void)power_off_and_sleep(engine);
            return -1;
        }
    }
    if (power_on_dynamic(engine) != 0 ||
        fast_clear_white(engine, NULL) != 0) {
        (void)power_off_and_sleep(engine);
        return -1;
    }

    memset(engine->dyn_buf, 0, sizeof(engine->dyn_buf));
    memset(engine->dyn_excitation, 0, sizeof(engine->dyn_excitation));
    engine->dyn_cur = 0U;
    engine->response_table = response_table;
    engine->dynamic_scans = 0U;
    engine->dynamic_start_us = b->time_us(b->ctx);
    engine->dynamic_active = true;
    engine->ui_valid = false;
    return 0;
}

int c1_epd_dynamic_step(c1_epd_engine *engine,
                        const uint8_t *ranks,
                        uint64_t target_due_us)
{
    const c1_epd_bus *b;
    const uint16_t *current;
    uint16_t *next_state;
    uint8_t black[C1_EPD_FRAME_BYTES];
    uint8_t white[C1_EPD_FRAME_BYTES];
    unsigned y, x;
    uint64_t due, now;

    if (engine == NULL || !engine->dynamic_active || ranks == NULL ||
        engine->response_table == NULL) {
        return -1;
    }
    b = engine->bus;
    current = engine->dyn_buf[engine->dyn_cur];
    next_state = engine->dyn_buf[engine->dyn_cur ^ 1U];
    memset(black, 0, sizeof(black));
    memset(white, 0, sizeof(white));

    for (y = 0U; y < C1_EPD_HEIGHT; ++y) {
        for (x = 0U; x < C1_EPD_WIDTH; ++x) {
            unsigned i = y * C1_EPD_WIDTH + x;
            uint8_t rank = ranks[i];
            unsigned packed, q, reserve, ex, eh, entry, code, pred, history_code;
            int target;

            if (rank > 31U) return -1;
            target = (int)k_rankq[rank];
            packed = current[i];
            q = packed & 8191U;
            reserve = packed >> 13;
            ex = (engine->dyn_excitation[i] * 219U) >> 8;
            eh = ex >> 6;
            if (eh > 31U) eh = 31U;
            entry = q & ~3U;
            if (target != (int)q) {
                size_t row_off = (size_t)eh * C1_EPD_RESPONSE_COLS;
                entry = engine->response_table[row_off + (size_t)(q >> 2) * 32U + rank];
            }
            code = (entry >> 13) & 3U;
            pred = (entry & 8191U) + (q & 3U);
            if (pred > 4096U) pred = 4096U;
            if (rank == 31U && code == 2U && pred >= 4010U) pred = 4096U;
            engine->dyn_excitation[i] = (uint16_t)(code == 2U ? (ex + 256U > 2047U ? 2047U : ex + 256U)
                                                               : (code != 0U ? 0U : ex));
            history_code = (0x64U >> (code * 2U)) & 3U;
            if (history_code != 0U) reserve = (history_code == 1U) ? 2U : 1U;
            next_state[i] = (uint16_t)(pred | (reserve << 13));
            if (code != 0U) {
                size_t j = (size_t)(y / 8U) * C1_EPD_WIDTH + x;
                uint8_t bit = (uint8_t)(1U << (7U - (y % 8U)));
                if (code & 2U) black[j] |= bit;
                if (code & 1U) white[j] |= bit;
            }
        }
    }

    if (finish_pending(engine) != 0) return -1;
    if (write_plane_dirty(engine, 0x24, white) != 0 ||
        write_plane_dirty(engine, 0x26, black) != 0) {
        return -1;
    }

    if (target_due_us > 0ULL) {
        due = target_due_us;
    } else {
        due = engine->dynamic_start_us + ((uint64_t)engine->dynamic_scans * 1000000ULL) / 30ULL + 40000ULL;
    }
    while ((now = b->time_us(b->ctx)) < due) {
        uint64_t diff = due - now;
        if (diff > 200ULL) {
            uint32_t slp = (diff - 100ULL > 20000ULL) ? 20000U : (uint32_t)(diff - 100ULL);
            b->sleep_us(b->ctx, slp);
        }
        pulse_heartbeat(b);
    }

    if (start_pending(engine) != 0) return -1;
    engine->dyn_cur ^= 1U;
    engine->dynamic_scans++;
    return 0;
}

int c1_epd_dynamic_end(c1_epd_engine *engine)
{
    int rc;
    if (engine == NULL || engine->bus == NULL) return -1;
    rc = power_off_and_sleep(engine);
    engine->dynamic_active = false;
    engine->response_table = NULL;
    return rc;
}
