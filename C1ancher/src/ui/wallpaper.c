#define _GNU_SOURCE
#include "ui/wallpaper.h"
#include "ui/wallpaper_default.h"
#include "security/sha256.h"

#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <unistd.h>

uint8_t c1_wallpaper_frame[C1_DISPLAY_FRAME_BYTES];
uint8_t c1_wallpaper_gray32_frame[C1_DISPLAY_WIDTH * C1_DISPLAY_HEIGHT];

static bool gray32_valid;
static uint8_t gray32_digest[C1_SHA256_SIZE];

bool c1_wallpaper_has_gray32(void)
{
    return gray32_valid;
}

const uint8_t *c1_wallpaper_gray32_digest(void)
{
    return gray32_valid ? gray32_digest : NULL;
}

static void clear_gray32(void)
{
    gray32_valid = false;
    memset(gray32_digest, 0, sizeof(gray32_digest));
}

static bool read_exact(int descriptor, uint8_t *buffer, size_t size)
{
    size_t used = 0U;
    while (used < size) {
        ssize_t amount = read(descriptor, buffer + used, size - used);
        if (amount < 0 && errno == EINTR) continue;
        if (amount <= 0) return false;
        used += (size_t)amount;
    }
    return true;
}

static void try_load_gray32(int parent)
{
    struct stat information;
    uint8_t header[C1_WALLPAPER_GRAY32_HEADER_BYTES];
    unsigned char raw_digest[C1_SHA256_SIZE];
    uint8_t extra;
    ssize_t amount;
    uint16_t version;
    size_t index;
    int descriptor;

    clear_gray32();
    c1_sha256(c1_wallpaper_frame, sizeof(c1_wallpaper_frame), raw_digest);
    descriptor = openat(parent, C1_WALLPAPER_GRAY32_FILENAME,
                        O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    if (descriptor < 0) return;
    if (fstat(descriptor, &information) != 0 ||
        !S_ISREG(information.st_mode) || information.st_nlink != 1 ||
        information.st_size != (off_t)C1_WALLPAPER_GRAY32_FILE_BYTES) {
        goto done;
    }
    if (!read_exact(descriptor, header, sizeof(header))) goto done;
    if (memcmp(header, C1_WALLPAPER_GRAY32_MAGIC, 6U) != 0) goto done;
    version = (uint16_t)((uint16_t)header[6] | ((uint16_t)header[7] << 8));
    if (version != 1U) goto done;
    if (memcmp(header + 8U, raw_digest, C1_SHA256_SIZE) != 0) goto done;
    if (!read_exact(descriptor, c1_wallpaper_gray32_frame, sizeof(c1_wallpaper_gray32_frame))) {
        goto done;
    }
    do {
        amount = read(descriptor, &extra, 1U);
    } while (amount < 0 && errno == EINTR);
    if (amount != 0 || fstat(descriptor, &information) != 0 ||
        information.st_size != (off_t)C1_WALLPAPER_GRAY32_FILE_BYTES) {
        goto done;
    }
    for (index = 0U; index < sizeof(c1_wallpaper_gray32_frame); ++index) {
        if (c1_wallpaper_gray32_frame[index] > 31U) {
            goto done;
        }
    }
    memcpy(gray32_digest, raw_digest, C1_SHA256_SIZE);
    gray32_valid = true;
done:
    (void)close(descriptor);
}

static bool read_frame(int parent)
{
    struct stat information;
    size_t used = 0U;
    bool loaded = false;
    uint8_t extra;
    ssize_t amount;
    int descriptor = openat(parent, C1_WALLPAPER_FILENAME,
                            O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    if (descriptor < 0) return false;
    if (fstat(descriptor, &information) != 0 ||
        !S_ISREG(information.st_mode) || information.st_nlink != 1 ||
        information.st_size != (off_t)sizeof(c1_wallpaper_frame)) goto done;
    while (used < sizeof(c1_wallpaper_frame)) {
        amount = read(descriptor, c1_wallpaper_frame + used,
                      sizeof(c1_wallpaper_frame) - used);
        if (amount < 0 && errno == EINTR) continue;
        if (amount <= 0) goto done;
        used += (size_t)amount;
    }
    do {
        amount = read(descriptor, &extra, 1U);
    } while (amount < 0 && errno == EINTR);
    loaded = amount == 0 && fstat(descriptor, &information) == 0 &&
             information.st_size == (off_t)sizeof(c1_wallpaper_frame);
done:
    (void)close(descriptor);
    return loaded;
}

bool c1_wallpaper_load_from(const char *directory)
{
    int parent = c1_media_open_directory(directory, false);
    bool loaded = parent >= 0 && read_frame(parent);
    clear_gray32();
    if (loaded) try_load_gray32(parent);
    if (parent >= 0) (void)close(parent);
    if (!loaded) memset(c1_wallpaper_frame, 0, sizeof(c1_wallpaper_frame));
    return loaded;
}

/* Publish a complete frame without replacing a file created by another process.
 * Linux 5.10 on the device supports RENAME_NOREPLACE on its storage filesystem. */
static bool publish_missing(int parent)
{
    char temporary[80];
    unsigned int attempt;
    int descriptor = -1;
    size_t used = 0U;
    bool published = false;
    for (attempt = 0U; attempt < 32U; ++attempt) {
        (void)snprintf(temporary, sizeof(temporary), ".wallpaper-%ld-%u.tmp", (long)getpid(), attempt);
        descriptor = openat(parent, temporary, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC | O_NOFOLLOW, 0644);
        if (descriptor >= 0 || errno != EEXIST) break;
    }
    if (descriptor < 0) return false;
    while (used < sizeof(c1_wallpaper_frame)) {
        ssize_t amount = write(descriptor, c1_wallpaper_frame + used, sizeof(c1_wallpaper_frame) - used);
        if (amount < 0 && errno == EINTR) continue;
        if (amount <= 0) goto done;
        used += (size_t)amount;
    }
    if (fchmod(descriptor, 0644) != 0 || fsync(descriptor) != 0) goto done;
    if (close(descriptor) != 0) {
        descriptor = -1;
        goto done;
    }
    descriptor = -1;
#ifdef SYS_renameat2
    if (syscall(SYS_renameat2, parent, temporary, parent, C1_WALLPAPER_FILENAME, 1U) == 0) {
        published = fsync(parent) == 0;
    } else if (errno == EEXIST) {
        published = read_frame(parent);
    }
#else
    /* Safe fallback for older host toolchains; never use replacing rename(). */
    if (linkat(parent, temporary, parent, C1_WALLPAPER_FILENAME, 0) == 0) {
        (void)unlinkat(parent, temporary, 0);
        published = fsync(parent) == 0;
    } else if (errno == EEXIST) {
        published = read_frame(parent);
    }
#endif
done:
    if (descriptor >= 0) (void)close(descriptor);
    (void)unlinkat(parent, temporary, 0);
    return published;
}

bool c1_wallpaper_load_or_default_from(const char *directory, const char *legacy)
{
    struct stat information;
    bool loaded = false;
    int parent = c1_media_open_directory(directory, true);
    clear_gray32();
    if (parent >= 0) {
        if (fstatat(parent, C1_WALLPAPER_FILENAME, &information, AT_SYMLINK_NOFOLLOW) == 0) {
            loaded = read_frame(parent);
        } else if (errno == ENOENT) {
            /* Migrate only the old fixed file, never an arbitrary image. */
            if (!c1_wallpaper_load_from(legacy)) {
                memcpy(c1_wallpaper_frame, c1_wallpaper_default, sizeof(c1_wallpaper_frame));
            }
            loaded = publish_missing(parent);
        }
        if (loaded) try_load_gray32(parent);
        (void)close(parent);
    }
    if (!loaded) {
        clear_gray32();
        memcpy(c1_wallpaper_frame, c1_wallpaper_default, sizeof(c1_wallpaper_frame));
    }
    return loaded;
}

void c1_wallpaper_load(void)
{
    (void)c1_wallpaper_load_or_default_from(C1_WALLPAPER_DIRECTORY, "/storage/mtp/pic");
}
