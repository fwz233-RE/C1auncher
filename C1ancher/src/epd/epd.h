#ifndef C1_EPD_H
#define C1_EPD_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define C1_EPD_WIDTH 296U
#define C1_EPD_HEIGHT 152U
#define C1_EPD_PIXELS (C1_EPD_WIDTH * C1_EPD_HEIGHT)
#define C1_EPD_FRAME_BYTES (C1_EPD_PIXELS / 8U)

#define C1_EPD_RESPONSE_ROWS 32U
#define C1_EPD_RESPONSE_COLS 32800U
#define C1_EPD_RESPONSE_ENTRIES (C1_EPD_RESPONSE_ROWS * C1_EPD_RESPONSE_COLS)
#define C1_EPD_RESPONSE_DATA_BYTES (C1_EPD_RESPONSE_ENTRIES * sizeof(uint16_t))
#define C1_EPD_RESPONSE_HEADER_BYTES 48U
#define C1_EPD_RESPONSE_FILE_BYTES (C1_EPD_RESPONSE_HEADER_BYTES + C1_EPD_RESPONSE_DATA_BYTES)
#define C1_EPD_RESPONSE_MAGIC "C1RESP01"
#define C1_EPD_DEFAULT_RESPONSE_PATH "/storage/c1/share/c1epd/pixel_response.bin"

typedef enum {
    C1_EPD_CLEAR_NATIVE = 0,
    C1_EPD_CLEAR_FAST_WHITE = 1,
    C1_EPD_CLEAR_NONE = 2
} c1_epd_clear_mode;

typedef struct {
    uint16_t x0;
    uint16_t y0;
    uint16_t x1;
    uint16_t y1;
} c1_epd_region;

typedef struct {
    void *ctx;
    int (*write)(void *ctx, uint8_t cmd, const uint8_t *data, size_t len);
    void (*reset)(void *ctx);
    int (*busy)(void *ctx);
    uint64_t (*time_us)(void *ctx);
    void (*sleep_us)(void *ctx, uint32_t us);
    void (*heartbeat)(void *ctx);
    int (*should_abort)(void *ctx);
    void (*on_power_state)(void *ctx, int touched, int hv_on, int asleep);
} c1_epd_bus;

typedef struct {
    const c1_epd_bus *bus;
    uint8_t plane_cache[2][C1_EPD_FRAME_BYTES];
    bool cache_valid[2];
    uint8_t ui_last[C1_EPD_FRAME_BYTES];
    bool ui_valid;
    uint64_t pending_start_us;
    bool hv_on;
    bool awake;
    bool dynamic_active;
    uint64_t dynamic_start_us;
    uint32_t dynamic_scans;
    const uint16_t *response_table;
    uint16_t dyn_buf[2][C1_EPD_PIXELS];
    uint16_t dyn_excitation[C1_EPD_PIXELS];
    unsigned dyn_cur;
} c1_epd_engine;

typedef struct {
    const char *name;
    uint64_t hash_addr;
    size_t hash_len;
    uint32_t expected_hash;
    uint64_t disp_active_addr;
    uint64_t gpio_pa_base;
} c1_epd_kernel_profile;

typedef struct {
    bool supported;
    bool mem_readable;
    bool hash_matched;
    bool mux_ok;
    const char *profile_name;
    uint32_t observed_hash;
    uint32_t r10;
    uint32_t r20;
    uint32_t r30;
    uint32_t disp_active;
    int busy;
    char uname_release[65];
    char uname_version[65];
    char reason[128];
} c1_epd_probe_result;

typedef struct c1_epd_hw c1_epd_hw;

/* Pure bus-level rendering engine (host-testable with mock bus). */
void c1_epd_engine_init(c1_epd_engine *engine, const c1_epd_bus *bus);
int c1_epd_render_static_gray32(c1_epd_engine *engine,
                                const uint8_t *ranks,
                                c1_epd_clear_mode clear_mode,
                                const c1_epd_region *region);
int c1_epd_render_fast_bw(c1_epd_engine *engine,
                          const uint8_t *frame,
                          bool force_initial_white);
int c1_epd_dynamic_begin(c1_epd_engine *engine,
                         const uint16_t *response_table,
                         bool native_clear);
int c1_epd_dynamic_step(c1_epd_engine *engine,
                        const uint8_t *ranks,
                        uint64_t target_due_us);
int c1_epd_dynamic_end(c1_epd_engine *engine);

/* Hardware probe, lease handoff, watchdog, and GPIO SPI backend. */
int c1_epd_hw_probe(c1_epd_probe_result *result);
c1_epd_hw *c1_epd_hw_open(int inherited_lease_fd, char *error, size_t error_size);
const c1_epd_bus *c1_epd_hw_bus(c1_epd_hw *hw);
void c1_epd_hw_heartbeat(c1_epd_hw *hw);
int c1_epd_hw_close(c1_epd_hw *hw);

/* Response table loader (validates C1RESP01 header + SHA-256 and mmaps). */
typedef struct {
    void *map_base;
    size_t map_len;
    const uint16_t *table;
    bool locked;
} c1_epd_response_map;

int c1_epd_response_load(const char *path,
                         c1_epd_response_map *out,
                         char *error,
                         size_t error_size);
void c1_epd_response_unload(c1_epd_response_map *map);

/* Built-in compressed EPD response table provisioning (.rodata -> /storage). */
typedef struct {
    /* Destination path for pixel_response.bin; NULL uses C1_EPD_DEFAULT_RESPONSE_PATH. */
    const char *dest_path;
    /* Optional gzip blob override (used by host tests); NULL uses compiled-in blob. */
    const unsigned char *gz_data;
    size_t gz_size;
    const char *expected_gz_sha256;
    const char *expected_bin_sha256;
    bool require_storage_mount;
    bool force_verify_body;
} c1_epd_response_bundle_config;

bool c1_epd_response_embedded(void);
const char *c1_epd_response_digest(void);
size_t c1_epd_response_gz_size(void);
bool c1_epd_response_prepare(const c1_epd_response_bundle_config *config,
                             char *out_path,
                             size_t out_path_size,
                             char *error,
                             size_t error_size);

/* CLI subcommand entry point: `C1ancher epd <probe|prepare|static|session> ...` */
int c1_epd_cli_main(int argc, char **argv);

#endif
