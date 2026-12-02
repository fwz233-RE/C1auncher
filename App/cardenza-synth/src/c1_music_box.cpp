#include "c1_music_box.h"

#include "c1_audio.h"

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstring>

extern "C" {
#include "text.h"
}

namespace c1 {

namespace {

constexpr double kPi = 3.14159265358979323846;
constexpr double kStepSec = 0.15;  // 100 BPM in 16th notes (exact match to guide-anim.js)
constexpr int kScaleMidi[8] = {60, 62, 64, 65, 67, 69, 71, 72};  // C4..C5
constexpr const char* kNoteNames[8] = {"C", "D", "E", "F", "G", "A", "B", "C"};

constexpr std::uint8_t kBayer4x4[16] = {
    0, 8, 2, 10,
    12, 4, 14, 6,
    3, 11, 1, 9,
    15, 7, 13, 5,
};

inline double EaseInOutQuad(double k) {
  if (k <= 0.0) return 0.0;
  if (k >= 1.0) return 1.0;
  return k < 0.5 ? 2.0 * k * k : 1.0 - std::pow(-2.0 * k + 2.0, 2.0) / 2.0;
}

struct GrayCanvas {
  std::uint8_t* px;
  int w = MusicBoxGuide::kWidth;
  int h = MusicBoxGuide::kHeight;

  void Clear(std::uint8_t rank) {
    std::memset(px, rank, static_cast<std::size_t>(w * h));
  }

  void Set(int x, int y, std::uint8_t rank) {
    if (x < 0 || x >= w || y < 0 || y >= h) return;
    px[y * w + x] = rank;
  }

  void Blend(int x, int y, std::uint8_t rank, float alpha) {
    if (x < 0 || x >= w || y < 0 || y >= h || alpha <= 0.01f) return;
    if (alpha >= 0.99f) {
      px[y * w + x] = rank;
      return;
    }
    const float bg = static_cast<float>(px[y * w + x]);
    const float out = bg + (static_cast<float>(rank) - bg) * alpha;
    px[y * w + x] = static_cast<std::uint8_t>(std::clamp(static_cast<int>(std::lround(out)), 0, 31));
  }

  void FillRect(int x, int y, int rw, int rh, std::uint8_t rank) {
    const int x0 = std::max(0, x);
    const int y0 = std::max(0, y);
    const int x1 = std::min(w, x + rw);
    const int y1 = std::min(h, y + rh);
    for (int yy = y0; yy < y1; ++yy) {
      std::memset(px + yy * w + x0, rank, static_cast<std::size_t>(std::max(0, x1 - x0)));
    }
  }

  void FillDitherRect(int x, int y, int rw, int rh, std::uint8_t fgRank, std::uint8_t bgRank, int density16) {
    const int x0 = std::max(0, x);
    const int y0 = std::max(0, y);
    const int x1 = std::min(w, x + rw);
    const int y1 = std::min(h, y + rh);
    for (int yy = y0; yy < y1; ++yy) {
      for (int xx = x0; xx < x1; ++xx) {
        const std::uint8_t b = kBayer4x4[((yy & 3) << 2) | (xx & 3)];
        px[yy * w + xx] = (b < density16) ? fgRank : bgRank;
      }
    }
  }

  void StrokeRect(int x, int y, int rw, int rh, std::uint8_t rank) {
    if (rw <= 0 || rh <= 0) return;
    FillRect(x, y, rw, 1, rank);
    FillRect(x, y + rh - 1, rw, 1, rank);
    FillRect(x, y, 1, rh, rank);
    FillRect(x + rw - 1, y, 1, rh, rank);
  }

  void DrawLine(int x0, int y0, int x1, int y1, std::uint8_t rank, float alpha = 1.0f) {
    int dx = std::abs(x1 - x0);
    int sx = x0 < x1 ? 1 : -1;
    int dy = -std::abs(y1 - y0);
    int sy = y0 < y1 ? 1 : -1;
    int err = dx + dy;
    for (;;) {
      Blend(x0, y0, rank, alpha);
      if (x0 == x1 && y0 == y1) break;
      int e2 = 2 * err;
      if (e2 >= dy) {
        err += dy;
        x0 += sx;
      }
      if (e2 <= dx) {
        err += dx;
        y0 += sy;
      }
    }
  }

  void FillEllipse(float cx, float cy, float rx, float ry, std::uint8_t rank, float alpha = 1.0f) {
    if (rx <= 0.2f || ry <= 0.2f) return;
    const int x0 = std::max(0, static_cast<int>(std::floor(cx - rx - 1.0f)));
    const int x1 = std::min(w - 1, static_cast<int>(std::ceil(cx + rx + 1.0f)));
    const int y0 = std::max(0, static_cast<int>(std::floor(cy - ry - 1.0f)));
    const int y1 = std::min(h - 1, static_cast<int>(std::ceil(cy + ry + 1.0f)));
    const float invRx2 = 1.0f / (rx * rx);
    const float invRy2 = 1.0f / (ry * ry);
    for (int y = y0; y <= y1; ++y) {
      const float dy = static_cast<float>(y) - cy;
      for (int x = x0; x <= x1; ++x) {
        const float dx = static_cast<float>(x) - cx;
        if (dx * dx * invRx2 + dy * dy * invRy2 <= 1.0f) {
          Blend(x, y, rank, alpha);
        }
      }
    }
  }

  void StrokeEllipse(float cx, float cy, float rx, float ry, std::uint8_t rank, bool bottomHalfOnly = false) {
    constexpr int kSegs = 48;
    const float endA = bottomHalfOnly ? static_cast<float>(kPi) : static_cast<float>(2.0 * kPi);
    int px0 = static_cast<int>(std::lround(cx + rx));
    int py0 = static_cast<int>(std::lround(cy));
    for (int i = 1; i <= kSegs; ++i) {
      const float a = endA * static_cast<float>(i) / static_cast<float>(kSegs);
      const int px1 = static_cast<int>(std::lround(cx + rx * std::cos(a)));
      const int py1 = static_cast<int>(std::lround(cy + ry * std::sin(a)));
      DrawLine(px0, py0, px1, py1, rank);
      px0 = px1;
      py0 = py1;
    }
  }

  void FillTooth(float x0, float y0Top, float y0Bot, float x1, float y1Top, float y1Bot, std::uint8_t rank) {
    const int ix0 = std::max(0, static_cast<int>(std::floor(x0)));
    const int ix1 = std::min(w - 1, static_cast<int>(std::ceil(x1)));
    const float span = std::max(1.0f, x1 - x0);
    for (int x = ix0; x <= ix1; ++x) {
      const float t = std::clamp((static_cast<float>(x) - x0) / span, 0.0f, 1.0f);
      const int yt = std::max(0, static_cast<int>(std::floor(y0Top + (y1Top - y0Top) * t)));
      const int yb = std::min(h - 1, static_cast<int>(std::ceil(y0Bot + (y1Bot - y0Bot) * t)));
      for (int y = yt; y <= yb; ++y) {
        Set(x, y, rank);
      }
    }
  }

  void DrawMiniChar(int x, int y, char c, std::uint8_t rank) {
    static const struct {
      char ch;
      std::uint16_t bits;
    } kFont[] = {
        {'0', 0b111'101'101'101'111}, {'1', 0b010'110'010'010'111},
        {'2', 0b111'001'111'100'111}, {'3', 0b111'001'111'001'111},
        {'4', 0b101'101'111'001'001}, {'5', 0b111'100'111'001'111},
        {'6', 0b111'100'111'101'111}, {'7', 0b111'001'001'010'010},
        {'8', 0b111'101'111'101'111}, {'9', 0b111'101'111'001'111},
        {'A', 0b010'101'111'101'101}, {'B', 0b110'101'110'101'110},
        {'C', 0b111'100'100'100'111}, {'D', 0b110'101'101'101'110},
        {'E', 0b111'100'110'100'111}, {'F', 0b111'100'110'100'100},
        {'G', 0b111'100'101'101'111}, {'H', 0b101'101'111'101'101},
        {'I', 0b111'010'010'010'111}, {'J', 0b001'001'001'101'111},
        {'K', 0b101'101'110'101'101}, {'L', 0b100'100'100'100'111},
        {'M', 0b101'111'101'101'101}, {'N', 0b111'101'101'101'101},
        {'O', 0b111'101'101'101'111}, {'P', 0b111'101'111'100'100},
        {'Q', 0b111'101'101'111'001}, {'R', 0b110'101'110'101'101},
        {'S', 0b111'100'111'001'111}, {'T', 0b111'010'010'010'010},
        {'U', 0b101'101'101'101'111}, {'V', 0b101'101'101'101'010},
        {'W', 0b101'101'101'111'101}, {'X', 0b101'101'010'101'101},
        {'Y', 0b101'101'010'010'010}, {'Z', 0b111'001'010'100'111},
        {'-', 0b000'000'111'000'000}, {'/', 0b001'001'010'100'100},
        {':', 0b000'010'000'010'000}, {'.', 0b000'000'000'000'010},
        {'+', 0b000'010'111'010'000},
    };
    if (c >= 'a' && c <= 'z') c = static_cast<char>(c - 'a' + 'A');
    for (const auto& entry : kFont) {
      if (entry.ch == c) {
        for (int r = 0; r < 5; ++r) {
          for (int col = 0; col < 3; ++col) {
            if ((entry.bits >> (14 - (r * 3 + col))) & 1u) {
              Set(x + col, y + r, rank);
            }
          }
        }
        return;
      }
    }
  }

  void DrawMiniText(int x, int y, const char* s, std::uint8_t rank) {
    while (*s) {
      DrawMiniChar(x, y, *s++, rank);
      x += 4;
    }
  }

  void DrawUtf8(int x, int y, const char* text, int maxW, std::uint8_t rank) {
    std::array<std::uint8_t, C1PKG_TEXT_FRAME_BYTES> mask{};
    c1pkg_text(mask.data(), x, y, text, maxW, 1);
    const int y0 = std::max(0, y);
    const int y1 = std::min(h, y + C1PKG_TEXT_HEIGHT);
    const int x0 = std::max(0, x);
    const int x1 = std::min(w, x + std::max(0, maxW));
    for (int yy = y0; yy < y1; ++yy) {
      const int rowBase = (yy / 8) * C1PKG_TEXT_FRAME_WIDTH;
      const std::uint8_t bit = static_cast<std::uint8_t>(0x80u >> (yy & 7));
      for (int xx = x0; xx < x1; ++xx) {
        if ((mask[rowBase + xx] & bit) != 0) {
          px[yy * w + xx] = rank;
        }
      }
    }
  }
};

// Draw a 3D rotating music box cylinder + bending steel comb teeth (supports full & miniature scale).
void DrawMusicBoxCylinder(GrayCanvas& c, float x, float y, float w, float h,
                          double phase, const std::vector<PinNote>& pins, bool dimmed = false) {
  const float sc = h / 90.0f;
  constexpr int lanes = 8;
  const float laneH = h / static_cast<float>(lanes);
  auto rowY = [&](int r) { return y + (static_cast<float>(lanes - r) - 0.5f) * laneH; };

  const int padX = std::max(2, static_cast<int>(6.0f * sc));
  const int padY = std::max(2, static_cast<int>(8.0f * sc));
  c.FillRect(static_cast<int>(x) - padX, static_cast<int>(y) - padY,
             static_cast<int>(w) + padX * 2, static_cast<int>(h) + padY * 2, 30);
  c.StrokeRect(static_cast<int>(x) - padX, static_cast<int>(y) - padY,
               static_cast<int>(w) + padX * 2, static_cast<int>(h) + padY * 2, dimmed ? 24 : 16);

  const float combW = w * 0.28f;
  const float cylX = x + combW - 4.0f * sc;
  const float cylW = x + w - cylX;
  const float contact = cylX + cylW * 0.10f;
  constexpr float visibleSteps = 8.0f;
  const float pxPerStep = (x + w - 3.0f * sc - contact) / visibleSteps;
  const float capRy = std::max(2.0f, 5.5f * sc);
  const float capCx = cylX + cylW * 0.5f;
  const float capRx = cylW * 0.5f;

  // Spindle
  c.FillRect(static_cast<int>(capCx - std::max(1.0f, 2.0f * sc)), static_cast<int>(y - capRy - 3.5f * sc),
             std::max(2, static_cast<int>(4.0f * sc)), std::max(2, static_cast<int>(capRy + 3.5f * sc)), dimmed ? 24 : 14);
  c.FillRect(static_cast<int>(capCx - std::max(1.0f, 2.0f * sc)), static_cast<int>(y + h),
             std::max(2, static_cast<int>(4.0f * sc)), std::max(2, static_cast<int>(capRy + 3.0f * sc)), dimmed ? 24 : 14);

  // Cylindrical 4x4 Bayer shading
  const int cols = (sc < 0.6f) ? 7 : 11;
  for (int b = 0; b < cols; ++b) {
    const float k = std::sin(static_cast<float>(kPi) * (static_cast<float>(b) + 0.5f) / static_cast<float>(cols));
    const int bx0 = static_cast<int>(cylX + static_cast<float>(b) * cylW / static_cast<float>(cols));
    const int bx1 = static_cast<int>(cylX + static_cast<float>(b + 1) * cylW / static_cast<float>(cols));
    const int density = std::max(1, static_cast<int>(std::lround(k * (dimmed ? 3.0f : 9.0f))));
    const std::uint8_t hi = dimmed ? 24 : static_cast<std::uint8_t>(std::clamp(22 - static_cast<int>(k * 10.0f), 10, 24));
    c.FillDitherRect(bx0, static_cast<int>(y), std::max(1, bx1 - bx0), static_cast<int>(h), hi, 29, density);
  }

  // Caps & edges
  const std::uint8_t rimRank = dimmed ? 22 : 10;
  c.FillEllipse(capCx, y + h, capRx, capRy, 26);
  c.StrokeEllipse(capCx, y + h, capRx, capRy, rimRank, true);
  c.FillEllipse(capCx, y, capRx, capRy, 28);
  c.StrokeEllipse(capCx, y, capRx, capRy, rimRank, false);
  c.DrawLine(static_cast<int>(cylX), static_cast<int>(y), static_cast<int>(cylX), static_cast<int>(y + h), rimRank);
  c.DrawLine(static_cast<int>(cylX + cylW), static_cast<int>(y), static_cast<int>(cylX + cylW), static_cast<int>(y + h), rimRank);

  auto depth = [&](float px) {
    const float u = std::clamp((px - cylX) / cylW, 0.0f, 1.0f);
    return std::sin(static_cast<float>(kPi) * u);
  };
  const double now = phase * 16.0;
  auto until = [&](double step) {
    double d = std::fmod(step - now, 16.0);
    if (d < 0.0) d += 16.0;
    return d;
  };

  // Rotating vertical ribs
  const double leftmost = (cylX - contact) / pxPerStep;
  const double rightmost = (cylX + cylW - contact) / pxPerStep;
  const int ribStride = (sc < 0.6f) ? 2 : 1;
  for (int k = 0; k < 16; k += ribStride) {
    double d = until(static_cast<double>(k) + 0.5);
    if (d > rightmost) d -= 16.0;
    if (d < leftmost || d > rightmost) continue;
    const float rx = contact + static_cast<float>(d) * pxPerStep;
    const float depthAt = depth(rx);
    const float u = std::min(1.0f, std::fabs(rx - capCx) / capRx);
    const float topY = y + capRy * std::sqrt(std::max(0.0f, 1.0f - u * u));
    c.DrawLine(static_cast<int>(std::lround(rx)), static_cast<int>(std::lround(topY)),
               static_cast<int>(std::lround(rx)), static_cast<int>(std::lround(y + h - 1)),
               31, 0.3f + 0.5f * depthAt);
  }

  // Top-cap ticks (full size)
  if (sc >= 0.6f) {
    constexpr int markCount = 12;
    const double markStep = 2.0 * kPi / static_cast<double>(markCount);
    const double markTurn = std::max(markStep, std::round(16.0 * pxPerStep / capRx / markStep) * markStep);
    const double turn = -phase * markTurn;
    for (int k = 0; k < markCount; ++k) {
      const double a = static_cast<double>(k) * markStep - turn;
      const float ca = static_cast<float>(std::cos(a));
      const float sa = static_cast<float>(std::sin(a));
      c.DrawLine(static_cast<int>(std::lround(capCx + capRx * 0.90f * ca)),
                 static_cast<int>(std::lround(y + capRy * 0.90f * sa)),
                 static_cast<int>(std::lround(capCx + capRx * 0.65f * ca)),
                 static_cast<int>(std::lround(y + capRy * 0.65f * sa)),
                 4, 0.35f + 0.55f * (sa + 1.0f) * 0.5f);
    }
  }

  // Pins
  const float pinR = std::max(1.2f, 3.0f * sc);
  for (const auto& p : pins) {
    double d = until(static_cast<double>(p.step));
    if (d > 15.4) d -= 16.0;
    if (d < -0.6 || d > visibleSteps) continue;
    const float pxPos = contact + static_cast<float>(d) * pxPerStep;
    const float depthAt = depth(pxPos);
    const float fade = d < 0.0 ? static_cast<float>(1.0 + d / 0.6)
                               : (d > visibleSteps - 0.7 ? static_cast<float>((visibleSteps - d) / 0.7) : 1.0f);
    const float alpha = std::clamp(fade, 0.0f, 1.0f) * (0.55f + 0.45f * depthAt);
    const float rX = pinR * (0.48f + 0.52f * depthAt);
    const float cy = rowY(p.row);
    c.FillEllipse(pxPos, cy, rX + 0.6f, pinR + 0.6f, 31, alpha * 0.8f);
    c.FillEllipse(pxPos, cy, rX, pinR, dimmed ? 16 : 0, alpha);
  }

  // Comb plate + 8 teeth
  const float baseX = x + combW * 0.48f;
  c.FillDitherRect(static_cast<int>(x), static_cast<int>(y - 1),
                   std::max(3, static_cast<int>(baseX - x + 1)), static_cast<int>(h + 2),
                   dimmed ? 20 : 12, 26, 7);
  c.StrokeRect(static_cast<int>(x), static_cast<int>(y - 1),
               std::max(3, static_cast<int>(baseX - x + 1)), static_cast<int>(h + 2), rimRank);
  if (sc >= 0.6f) {
    c.FillEllipse(x + combW * 0.16f, y + h * 0.18f, 2.0f * sc, 2.0f * sc, 30);
    c.StrokeEllipse(x + combW * 0.16f, y + h * 0.18f, 2.0f * sc, 2.0f * sc, 10);
    c.FillEllipse(x + combW * 0.16f, y + h * 0.82f, 2.0f * sc, 2.0f * sc, 30);
    c.StrokeEllipse(x + combW * 0.16f, y + h * 0.82f, 2.0f * sc, 2.0f * sc, 10);
  }

  const float tipX = contact + 2.5f * sc;
  for (int row = 0; row < lanes; ++row) {
    double next = 99.0;
    double since = 99.0;
    for (const auto& p : pins) {
      if (p.row != row) continue;
      const double d = until(static_cast<double>(p.step));
      next = std::min(next, d);
      since = std::min(since, std::fmod(16.0 - d, 16.0));
    }
    float bend = 0.0f;
    if (!dimmed) {
      if (next < 0.35) {
        bend = -static_cast<float>(1.0 - next / 0.35) * 1.8f * sc;
      } else if (since < 3.0) {
        bend = static_cast<float>(1.4 * sc * std::exp(-since / 0.7) * std::cos(since * kPi * 2.5));
      }
    }
    const float cy = rowY(row);
    const float hb = std::max(0.8f, laneH * 0.24f);
    const float ht = std::max(0.5f, laneH * 0.12f);
    const std::uint8_t toothRank = dimmed ? 22 : ((since < 1.6) ? 0 : 10);
    c.FillTooth(baseX, cy - hb, cy + hb, tipX, cy - ht + bend, cy + ht + bend, toothRank);
  }
}

}  // namespace

MusicBoxGuide::MusicBoxGuide() {
  Reset();
}

void MusicBoxGuide::LoadPreset(int idx) {
  presetIndex_ = ((idx % kPresetCount) + kPresetCount) % kPresetCount;
  switch (presetIndex_) {
    case 0:
      // Classic Twinkle melody (C C G G A A G) matching cardenza.203.io guide-anim.js
      pins_ = {{0, 0}, {2, 0}, {4, 4}, {6, 4}, {8, 5}, {10, 5}, {12, 4}};
      break;
    case 1:
      // Pachelbel Canon arpeggio in C (C5 G4 A4 E4 F4 C4 F4 G4)
      pins_ = {{0, 7}, {2, 4}, {4, 5}, {6, 2}, {8, 3}, {10, 0}, {12, 3}, {14, 4}};
      break;
    case 2:
      // Bright sparkling pentatonic chime loop
      pins_ = {{0, 2}, {1, 4}, {2, 5}, {4, 7}, {6, 5}, {7, 4},
               {8, 2}, {10, 1}, {12, 0}, {13, 2}, {14, 4}, {15, 7}};
      break;
  }
  lastAudioStep_ = -1;
}

const char* MusicBoxGuide::PresetName() const {
  static constexpr const char* kNames[kPresetCount] = {"小星星", "卡农", "晴空"};
  return kNames[std::clamp(presetIndex_, 0, kPresetCount - 1)];
}

void MusicBoxGuide::CyclePreset() {
  LoadPreset(presetIndex_ + 1);
}

void MusicBoxGuide::ClearPins() {
  pins_.clear();
}

void MusicBoxGuide::TogglePaused(double nowSec) {
  if (paused_) {
    paused_ = false;
    startSec_ = nowSec - pausedElapsedSec_;
    nowSec_ = nowSec;
    lastAudioStep_ = -1;
  } else {
    pausedElapsedSec_ = std::max(0.0, nowSec - startSec_);
    nowSec_ = nowSec;
    paused_ = true;
    SilenceGuideVoices();
  }
}

void MusicBoxGuide::Reset() {
  LoadPreset(0);
  // T1 Drums: kick (row 1), snare (row 4), hi-hat (row 6)
  drumPins_ = {{0, 1}, {0, 6}, {2, 6}, {4, 4}, {4, 6}, {6, 6},
               {8, 1}, {8, 6}, {10, 6}, {12, 4}, {12, 6}, {14, 6}};
  // T3 Chords: steps 0, 8, 12
  chordPins_ = {{0, 2}, {0, 5}, {8, 2}, {8, 5}, {12, 2}, {12, 5}};
  // T4 Bass: steps 0, 6, 8, 12
  bassPins_ = {{0, 0}, {0, 3}, {6, 0}, {6, 3}, {8, 0}, {8, 3}, {12, 0}, {12, 3}};

  stepIndex_ = 0;
  fromStepIndex_ = 0;
  paused_ = false;
  pausedElapsedSec_ = 0.0;
  fourTrackDemo_ = false;
  trackBoxEnabled_ = {true, true, true, true};
  cursorStep_ = 0;
  cursorRow_ = 0;
  lastAudioStep_ = -1;
  lastVisualTick_ = -1;
}

void MusicBoxGuide::SetActive(bool active) {
  if (active_ == active) return;
  active_ = active;
  lastAudioStep_ = -1;
  if (!active_) {
    SilenceGuideVoices();
  }
}

void MusicBoxGuide::SetStepIndex(int idx, double nowSec) {
  idx = std::clamp(idx, 0, kPageCount - 1);
  if (idx == stepIndex_) return;
  fromStepIndex_ = stepIndex_;
  stepIndex_ = idx;
  stepChangedSec_ = nowSec;
  startSec_ = nowSec;
  lastAudioStep_ = -1;
}

void MusicBoxGuide::NextStep(double nowSec) {
  SetStepIndex(stepIndex_ + 1, nowSec);
}

void MusicBoxGuide::PrevStep(double nowSec) {
  SetStepIndex(stepIndex_ - 1, nowSec);
}

void MusicBoxGuide::ToggleFourTrackDemo() {
  fourTrackDemo_ = !fourTrackDemo_;
}

bool MusicBoxGuide::TrackBoxEnabled(int track) const {
  return track >= 0 && track < 4 ? trackBoxEnabled_[static_cast<std::size_t>(track)] : false;
}

void MusicBoxGuide::ToggleTrackBox(int track) {
  if (track < 0 || track >= 4) return;
  trackBoxEnabled_[static_cast<std::size_t>(track)] = !trackBoxEnabled_[static_cast<std::size_t>(track)];
}

void MusicBoxGuide::MovePitchRow(int delta) {
  cursorRow_ = std::clamp(cursorRow_ + delta, 0, kRows - 1);
}

void MusicBoxGuide::SelectPitchRow(int row, bool audition) {
  cursorRow_ = std::clamp(row, 0, kRows - 1);
  if (audition && soundEnabled_) {
    TriggerGuideVoice(GuideVoiceKind::Bell, kScaleMidi[cursorRow_] + 12, 0.9f);
  }
}

void MusicBoxGuide::MoveStepCursor(int delta) {
  cursorStep_ = (cursorStep_ + delta + kSteps) % kSteps;
}

bool MusicBoxGuide::HasPin(int step, int row) const {
  for (const auto& p : pins_) {
    if (p.step == step && p.row == row) return true;
  }
  return false;
}

void MusicBoxGuide::TogglePinAt(int step, int row, bool audition) {
  step = std::clamp(step, 0, kSteps - 1);
  row = std::clamp(row, 0, kRows - 1);
  for (auto it = pins_.begin(); it != pins_.end(); ++it) {
    if (it->step == step && it->row == row) {
      pins_.erase(it);
      return;
    }
  }
  pins_.push_back(PinNote{step, row});
  if (audition && soundEnabled_) {
    TriggerGuideVoice(stepIndex_ == 0 ? GuideVoiceKind::Bell : GuideVoiceKind::Piano,
                      kScaleMidi[row] + (stepIndex_ == 0 ? 12 : 0), 0.95f);
  }
}

void MusicBoxGuide::TogglePinAtCursor() {
  TogglePinAt(cursorStep_, cursorRow_, true);
}

void MusicBoxGuide::TriggerStepAudio(int step) {
  if (!soundEnabled_) return;

  if (stepIndex_ == 0) {
    for (const auto& p : pins_) {
      if (p.step == step) {
        TriggerGuideVoice(GuideVoiceKind::Bell, kScaleMidi[p.row] + 12, 0.95f);
      }
    }
    return;
  }

  const bool playEnsemble = (stepIndex_ == 1) || (fourTrackDemo_ && stepIndex_ >= 2);
  const bool t1 = (stepIndex_ == 1) ? trackBoxEnabled_[0] : playEnsemble;
  const bool t2 = (stepIndex_ == 1) ? trackBoxEnabled_[1] : true;
  const bool t3 = (stepIndex_ == 1) ? trackBoxEnabled_[2] : playEnsemble;
  const bool t4 = (stepIndex_ == 1) ? trackBoxEnabled_[3] : playEnsemble;

  if (t1) {
    if (step == 0 || step == 8) TriggerGuideVoice(GuideVoiceKind::Kick, 36, 0.95f);
    if (step == 4 || step == 12) TriggerGuideVoice(GuideVoiceKind::Snare, 38, 0.85f);
    if (step % 2 == 0) TriggerGuideVoice(GuideVoiceKind::Hat, 42, 0.65f);
  }
  if (t2) {
    for (const auto& p : pins_) {
      if (p.step == step) {
        TriggerGuideVoice(GuideVoiceKind::Piano, kScaleMidi[p.row], 0.90f);
      }
    }
  }
  if (t3) {
    if (step == 0 || step == 12) TriggerGuideVoice(GuideVoiceKind::Chord, 60, 0.72f);
    if (step == 8) TriggerGuideVoice(GuideVoiceKind::Chord, 65, 0.72f);
  }
  if (t4) {
    if (step == 0 || step == 12) TriggerGuideVoice(GuideVoiceKind::Bass, 36, 0.85f);
    if (step == 6) TriggerGuideVoice(GuideVoiceKind::Bass, 43, 0.80f);
    if (step == 8) TriggerGuideVoice(GuideVoiceKind::Bass, 41, 0.85f);
  }
}

bool MusicBoxGuide::Tick(double nowSec) {
  if (!active_) return false;
  if (startSec_ == 0.0) startSec_ = nowSec;
  if (paused_) {
    return false;
  }
  nowSec_ = nowSec;

  const double elapsed = std::max(0.0, nowSec - startSec_);
  const int curStep = static_cast<int>(std::floor(elapsed / kStepSec)) % kSteps;
  if (curStep != lastAudioStep_) {
    lastAudioStep_ = curStep;
    TriggerStepAudio(curStep);
  }

  const int vtick = static_cast<int>(std::floor(elapsed * 10.0));
  if (vtick != lastVisualTick_) {
    lastVisualTick_ = vtick;
    return true;
  }
  return false;
}

void MusicBoxGuide::RenderGray32(std::uint8_t* gray32) const {
  GrayCanvas c{gray32};
  c.Clear(0);

  // ---- Top Header (y=0..17) ----
  c.FillRect(0, 0, kWidth, 17, 0);
  c.FillRect(0, 17, kWidth, 1, 31);
  char headerBuf[96];
  const char* baseTitle =
      stepIndex_ == 0 ? "八音盒"
      : (stepIndex_ == 1 ? "四台合奏"
      : (stepIndex_ == 2 ? (fourTrackDemo_ ? "四轨网格" : "16步音序")
                         : "点格编曲"));
  std::snprintf(headerBuf, sizeof(headerBuf), "%s·%s%s",
                baseTitle, PresetName(), paused_ ? " [停]" : "");
  c.DrawUtf8(4, 1, headerBuf, 208, 31);

  // 4 step pills [1] [2] [3] [4]
  for (int i = 0; i < kPageCount; ++i) {
    const int px = 216 + i * 20;
    const bool active = (i == stepIndex_);
    c.FillRect(px, 2, 16, 13, active ? 31 : 0);
    c.StrokeRect(px, 2, 16, 13, 31);
    char num[2] = {static_cast<char>('1' + i), '\0'};
    c.DrawMiniText(px + 6, 6, num, active ? 0 : 31);
  }

  // ---- Dark Studio Stage (y=18..133) ----
  c.FillRect(0, 18, kWidth, 116, 31);

  const double elapsed = paused_ ? pausedElapsedSec_ : std::max(0.0, nowSec_ - startSec_);
  const double stepFloat = std::fmod(elapsed / kStepSec, static_cast<double>(kSteps));
  const int curStep = static_cast<int>(std::floor(stepFloat)) % kSteps;
  const double phase = stepFloat / static_cast<double>(kSteps);
  const double transK = EaseInOutQuad((nowSec_ - stepChangedSec_) / 0.55);

  if (stepIndex_ == 0) {
    // ---- Step 1: Single 3D Rotating Music Box Cylinder ----
    DrawMusicBoxCylinder(c, 58.0f, 32.0f, 176.0f, 88.0f, phase, pins_, false);
    c.DrawMiniText(6, 22, "COMB", 10);
    c.DrawMiniText(246, 22, "DRUM", 10);
    for (int b = 0; b < 4; ++b) {
      const int bx = 252 + b * 9;
      c.FillRect(bx, 118, 6, 6, (curStep / 4) == b ? 0 : 18);
    }
  } else if (stepIndex_ == 1) {
    // ---- Step 2: 2x2 Grid of FOUR Synchronized 3D Music Boxes (Drums / Piano / Chords / Bass) ----
    const std::vector<PinNote>* allPins[4] = {&drumPins_, &pins_, &chordPins_, &bassPins_};
    const char* tags[4] = {"Q:T1 DRUM", "W:T2 PIANO", "E:T3 CHORD", "R:T4 BASS"};
    for (int i = 0; i < 4; ++i) {
      const int col = i % 2;
      const int row = i / 2;
      const float bx = 20.0f + static_cast<float>(col) * 144.0f;
      const float by = 24.0f + static_cast<float>(row) * 57.0f;
      const bool on = trackBoxEnabled_[static_cast<std::size_t>(i)];
      DrawMusicBoxCylinder(c, bx, by, 108.0f, 39.0f, phase, *allPins[i], !on);
      c.DrawMiniText(static_cast<int>(bx) + 6, static_cast<int>(by) + 44, tags[i], on ? 0 : 20);
      c.DrawMiniText(static_cast<int>(bx) + 74, static_cast<int>(by) + 44, on ? "ON" : "MUTE", on ? 6 : 22);
    }
  } else {
    // ---- Step 3 & Step 4: Unrolled 8x16 Sequencer Grid (+ Step 4 4x4 Virtual Key Matrix) ----
    const bool showKeys = (stepIndex_ == 3);
    const float unrollScale = (fromStepIndex_ <= 1 && stepIndex_ == 2) ? static_cast<float>(0.35 + 0.65 * transK) : 1.0f;

    const int gx = 18;
    const int gy = 30;
    const int fullGw = showKeys ? 192 : 256;
    const int gw = static_cast<int>(static_cast<float>(fullGw) * unrollScale);
    const int gh = 88;
    const int cellH = gh / kRows;

    for (int b = 0; b < 4; ++b) {
      const int bx0 = gx + (b * gw) / 4 + 2;
      const int bx1 = gx + ((b + 1) * gw) / 4 - 2;
      c.FillRect(bx0, gy - 4, std::max(1, bx1 - bx0), 1, 14);
      char btxt[4] = {'B', static_cast<char>('1' + b), '\0', '\0'};
      c.DrawMiniText((bx0 + bx1) / 2 - 4, gy - 11, btxt, 10);
    }

    for (int r = 0; r < kRows; ++r) {
      const int cy = gy + (kRows - 1 - r) * cellH;
      c.DrawMiniText(5, cy + 3, kNoteNames[r], (showKeys && r == cursorRow_) ? 0 : 12);
    }

    for (int r = 0; r < kRows; ++r) {
      const int cy = gy + (kRows - 1 - r) * cellH;
      for (int s = 0; s < kSteps; ++s) {
        const int cx0 = gx + (s * gw) / kSteps;
        const int cx1 = gx + ((s + 1) * gw) / kSteps;
        const int cw = std::max(2, cx1 - cx0);
        const bool on = HasPin(s, r);
        const bool isPlay = (s == curStep);
        const bool isCursor = (showKeys && s == cursorStep_ && r == cursorRow_);

        c.FillRect(cx0 + 1, cy + 1, cw - 1, cellH - 1, (s % 4 == 0) ? 27 : 30);
        c.StrokeRect(cx0, cy, cw + 1, cellH + 1, 22);

        if (on) {
          if (isPlay) {
            c.FillRect(cx0 + 1, cy + 1, cw - 1, cellH - 1, 0);
          } else {
            c.FillDitherRect(cx0 + 1, cy + 1, cw - 1, cellH - 1, 4, 16, 11);
          }
        }
        if (isCursor) {
          c.StrokeRect(cx0, cy, cw + 1, cellH + 1, 0);
        }
      }
    }

    for (int s = 0; s < kSteps; s += 2) {
      const int cx = gx + (s * gw) / kSteps + 2;
      char snum[4];
      std::snprintf(snum, sizeof(snum), "%d", s + 1);
      c.DrawMiniText(cx, gy + gh + 4, snum, (s % 4 == 0) ? 8 : 16);
    }

    const int headX = gx + static_cast<int>((stepFloat / static_cast<double>(kSteps)) * static_cast<double>(gw));
    c.FillRect(headX, gy - 2, 2, gh + 4, 0);

    if (!showKeys) {
      c.DrawMiniText(280, 32, "T1", fourTrackDemo_ ? 0 : 18);
      c.DrawMiniText(280, 52, "T2", 0);
      c.DrawMiniText(280, 72, "T3", fourTrackDemo_ ? 0 : 18);
      c.DrawMiniText(280, 92, "T4", fourTrackDemo_ ? 0 : 18);
    }

    if (showKeys) {
      c.DrawMiniText(224, 21, "4X4 GRID", 8);
      const int kx = 218;
      const int ky = 31;
      const int ks = 16;
      const int kg = 2;
      for (int i = 0; i < 16; ++i) {
        const int col = i % 4;
        const int row = i / 4;
        const int bx = kx + col * (ks + kg);
        const int by = ky + row * (ks + kg);
        bool anyNoteOnStep = false;
        for (const auto& p : pins_) {
          if (p.step == i) {
            anyNoteOnStep = true;
            break;
          }
        }
        const bool isPlay = (i == curStep);
        const bool isCur = (i == cursorStep_);
        if (isPlay) {
          c.FillRect(bx, by, ks, ks, 0);
        } else if (anyNoteOnStep) {
          c.FillDitherRect(bx, by, ks, ks, 6, 22, 9);
        } else {
          c.FillRect(bx, by, ks, ks, 27);
        }
        c.StrokeRect(bx, by, ks, ks, isCur ? 0 : 14);
        char kn[4];
        std::snprintf(kn, sizeof(kn), "%d", i + 1);
        c.DrawMiniText(bx + 2, by + 2, kn, isPlay ? 31 : 10);
      }
      c.DrawMiniText(218, 108, "Q-I:1-8", 10);
      c.DrawMiniText(218, 116, "A-K:9-16", 10);
      c.DrawMiniText(218, 124, "Z-DEL:NT", 10);
    }
  }

  // ---- Bottom Caption Bar (y=134..151) ----
  c.FillRect(0, 134, kWidth, 18, 0);
  c.FillRect(0, 134, kWidth, 1, 31);
  const char* footer =
      stepIndex_ == 0 ? "空格停/播 P换曲 →四台八音盒 OK工作台"
      : (stepIndex_ == 1 ? "QWER开关单轨 P换曲 →展开网格 OK工作台"
      : (stepIndex_ == 2 ? (fourTrackDemo_ ? "四轨开 ↑↓切单轨 P换曲 →4x4交互" : "空格停/播 ↑↓四轨合奏 P换曲 →4x4")
                         : "QI/AK点格 Z-DEL换音 P换曲 O清空"));
  c.DrawUtf8(4, 136, footer, 288, 31);
}

}  // namespace c1
