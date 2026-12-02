#ifndef C1_CARDENZA_IME_LAYOUT_H
#define C1_CARDENZA_IME_LAYOUT_H

#include "c1_ime_client.h"

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

typedef struct {
    unsigned int x;
    unsigned int box_width;
    unsigned int text_x;
    unsigned int text_width;
} c1_ime_candidate_slot;

typedef struct {
    unsigned int count;
    c1_ime_candidate_slot slots[C1_IME_MAX_CANDIDATES];
} c1_ime_candidate_layout;

/* Adaptive horizontal layout for 1..5 candidates inside [left, left + width).
 * Short candidates yield unused pixels to longer words; when total width
 * exceeds the strip, the highlighted candidate is expanded first so moving
 * left/right lets the user read any long candidate in full. */
void c1_ime_layout_candidates(const struct c1_ime_response *view,
                              unsigned int left,
                              unsigned int width,
                              bool compact_digit_prefix,
                              c1_ime_candidate_layout *out);

/* Fit preedit inside max_width pixels. If preedit is wider than max_width,
 * trim leading UTF-8 code points and prefix ".." so the newly typed tail
 * remains visible. */
void c1_ime_fit_preedit(char *out, size_t out_size, const char *preedit, unsigned int max_width);

#endif
