#ifndef C1_IME_BUNDLE_H
#define C1_IME_BUNDLE_H

#include <stdbool.h>
#include <stddef.h>

#define C1_IME_RUNTIME_ROOT "/storage/c1/ime-runtime"

typedef struct {
    /* Root where extracted runtime versions live. Defaults to C1_IME_RUNTIME_ROOT. */
    const char *runtime_root;
    /* Optional archive override (used by host tests). NULL uses the compiled-in blob. */
    const unsigned char *archive_data;
    size_t archive_size;
    const char *expected_sha256;
    bool require_storage_mount;
    bool require_prebuilt_files;
} c1_ime_bundle_config;

bool c1_ime_bundle_embedded(void);
const char *c1_ime_bundle_digest(void);
size_t c1_ime_bundle_size(void);

/* Ensure the built-in IME runtime is extracted and verified under runtime_root.
 * Fast path: if versions/<digest16> already matches expected_sha256 and passes
 * file checks, returns immediately without reading the compressed archive bytes
 * (so embedded .rodata pages stay unloaded from RAM after first-boot extract). */
bool c1_ime_bundle_prepare(const c1_ime_bundle_config *config,
                           char *exe_path, size_t exe_size,
                           char *shared_path, size_t shared_size,
                           char *error, size_t error_size);

/* Read-only resolution of an already-prepared runtime under runtime_root. */
bool c1_ime_bundle_resolve(const char *runtime_root,
                           char *exe_path, size_t exe_size,
                           char *shared_path, size_t shared_size);

#endif
