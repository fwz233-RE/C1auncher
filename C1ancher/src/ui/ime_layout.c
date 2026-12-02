#include "ui/ime_layout.h"
#include "pkg/text.h"

#include <stdio.h>
#include <string.h>

static unsigned int clamp_u(unsigned int value, unsigned int limit)
{
    return value > limit ? limit : value;
}

void c1_ime_layout_candidates(const struct c1_ime_response *view,
                              unsigned int left,
                              unsigned int width,
                              bool compact_digit_prefix,
                              c1_ime_candidate_layout *out)
{
    unsigned int natural[C1_IME_MAX_CANDIDATES] = {0};
    unsigned int minimum[C1_IME_MAX_CANDIDATES] = {0};
    unsigned int assigned[C1_IME_MAX_CANDIDATES] = {0};
    unsigned int count, i, gap, pad, overhead, budget, total_natural = 0U, total_min = 0U;
    unsigned int highlighted;

    if (!out) return;
    memset(out, 0, sizeof(*out));
    if (!view || !width) return;

    count = view->candidate_count;
    if (count > C1_IME_MAX_CANDIDATES) count = C1_IME_MAX_CANDIDATES;
    if (count == 0U) return;

    /* 1px inner margin on each side of a slot (2px total) plus gap between slots. */
    pad = 2U;
    gap = 2U;
    overhead = count * pad + (count > 1U ? (count - 1U) * gap : 0U);
    if (width <= overhead + count) {
        gap = 0U;
        pad = 0U;
        overhead = 0U;
    }
    budget = width > overhead ? width - overhead : 0U;
    if (budget == 0U) return;

    highlighted = view->highlighted_candidate < count ? view->highlighted_candidate : 0U;
    for (i = 0U; i < count; ++i) {
        unsigned int prefix_w = compact_digit_prefix ? 9U : 16U;
        int cand_w = c1pkg_text_width(view->candidates[i]);
        unsigned int text_w = prefix_w + (cand_w > 0 ? (unsigned int)cand_w : 0U);
        if (text_w > budget) text_w = budget;
        natural[i] = text_w;
        minimum[i] = clamp_u(text_w, prefix_w + 16U);
        total_natural += natural[i];
        total_min += minimum[i];
    }

    if (total_natural <= budget) {
        for (i = 0U; i < count; ++i) assigned[i] = natural[i];
    } else if (total_min >= budget) {
        unsigned int share = budget / count;
        unsigned int extra = budget % count;
        for (i = 0U; i < count; ++i) {
            assigned[i] = share + (i == highlighted ? extra : 0U);
        }
    } else {
        unsigned int remaining = budget - total_min;
        unsigned int hi_need;
        for (i = 0U; i < count; ++i) assigned[i] = minimum[i];

        /* Prioritize the highlighted candidate so moving left/right lets the
         * user inspect any multi-character idiom without truncation. */
        hi_need = natural[highlighted] > assigned[highlighted]
                      ? natural[highlighted] - assigned[highlighted]
                      : 0U;
        if (hi_need > remaining) hi_need = remaining;
        assigned[highlighted] += hi_need;
        remaining -= hi_need;

        /* Distribute remaining width iteratively across candidates that still
         * want more pixels, giving preference to earlier candidates on ties. */
        while (remaining > 0U) {
            unsigned int hungry = 0U;
            unsigned int step;
            for (i = 0U; i < count; ++i) {
                if (assigned[i] < natural[i]) ++hungry;
            }
            if (hungry == 0U) break;
            step = remaining / hungry;
            if (step == 0U) step = 1U;
            for (i = 0U; i < count && remaining > 0U; ++i) {
                unsigned int need;
                if (assigned[i] >= natural[i]) continue;
                need = natural[i] - assigned[i];
                if (need > step) need = step;
                if (need > remaining) need = remaining;
                assigned[i] += need;
                remaining -= need;
            }
        }
    }

    out->count = count;
    {
        unsigned int cursor = left;
        for (i = 0U; i < count; ++i) {
            unsigned int box_w = assigned[i] + pad;
            if (cursor + box_w > left + width) {
                box_w = cursor < left + width ? (left + width) - cursor : 0U;
            }
            out->slots[i].x = cursor;
            out->slots[i].box_width = box_w;
            out->slots[i].text_x = cursor + (pad / 2U);
            out->slots[i].text_width = box_w > pad ? box_w - pad : box_w;
            cursor += box_w + gap;
        }
    }
}

void c1_ime_fit_preedit(char *out, size_t out_size, const char *preedit, unsigned int max_width)
{
    size_t length;
    const char *start;
    unsigned int tail_budget;

    if (!out || out_size == 0U) return;
    out[0] = '\0';
    if (!preedit || !preedit[0]) return;

    length = strlen(preedit);
    if (length < out_size && c1pkg_text_width(preedit) <= (int)max_width) {
        memcpy(out, preedit, length + 1U);
        return;
    }

    if (out_size <= 3U || max_width <= 16U) {
        return;
    }

    tail_budget = max_width - 16U; /* Reserve 16px for leading ".." */
    start = preedit;
    while (*start) {
        size_t rem = strlen(start);
        if (rem + 2U < out_size && c1pkg_text_width(start) <= (int)tail_budget) {
            break;
        }
        ++start;
        while (*start && (((unsigned char)*start) & 0xc0U) == 0x80U) {
            ++start;
        }
    }
    snprintf(out, out_size, "..%s", start);
}
