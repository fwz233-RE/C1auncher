#ifndef C1_UI_WALLPAPER_H
#define C1_UI_WALLPAPER_H

#include <stdbool.h>
#include <stdint.h>

#include "display/frame.h"

#include "platform/media_directories.h"

#define C1_WALLPAPER_DIRECTORY C1_PICTURES_DIRECTORY
#define C1_WALLPAPER_FILENAME "wallpaper.raw"
#define C1_WALLPAPER_GRAY32_FILENAME "wallpaper.gray32"
#define C1_WALLPAPER_GRAY32_MAGIC "C1GW01"
#define C1_WALLPAPER_GRAY32_HEADER_BYTES 40U
#define C1_WALLPAPER_GRAY32_DIGEST_BYTES 32U
#define C1_WALLPAPER_GRAY32_PIXELS (C1_DISPLAY_WIDTH * C1_DISPLAY_HEIGHT)
#define C1_WALLPAPER_GRAY32_FILE_BYTES (C1_WALLPAPER_GRAY32_HEADER_BYTES + C1_WALLPAPER_GRAY32_PIXELS)

extern uint8_t c1_wallpaper_frame[C1_DISPLAY_FRAME_BYTES];
extern uint8_t c1_wallpaper_gray32_frame[C1_DISPLAY_WIDTH * C1_DISPLAY_HEIGHT];

/* Whether a verified wallpaper.gray32 matching the loaded wallpaper.raw is ready. */
bool c1_wallpaper_has_gray32(void);

/* 32-byte SHA-256 of the matched wallpaper.raw, or NULL when gray32 is unavailable. */
const uint8_t *c1_wallpaper_gray32_digest(void);

/* Load the fixed raw frame, provisioning the original default when absent.
 * An unreadable file/storage uses the built-in default without overwriting it. */
void c1_wallpaper_load(void);

/* Injectable directory variant; returns whether a complete on-disk frame is available. */
bool c1_wallpaper_load_or_default_from(const char *directory, const char *legacy);

/* Read-only raw loader. */
bool c1_wallpaper_load_from(const char *directory);

#endif
