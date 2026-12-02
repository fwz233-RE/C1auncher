#include "c1_render.h"

#include <algorithm>
#include <array>
#include <cstdio>
#include <cstring>

extern "C" {
#include "c1_ime_layout.h"
#include "text.h"
}

namespace c1 {

namespace {

constexpr std::uint8_t kBayer4x4[16] = {
    0, 8, 2, 10,
    12, 4, 14, 6,
    3, 11, 1, 9,
    15, 7, 13, 5,
};

void FillRect(std::uint8_t* g, int x, int y, int w, int h, std::uint8_t rank) {
  const int x0 = std::max(0, x);
  const int y0 = std::max(0, y);
  const int x1 = std::min(kDisplayWidth, x + w);
  const int y1 = std::min(kDisplayHeight, y + h);
  for (int yy = y0; yy < y1; ++yy) {
    std::memset(g + yy * kDisplayWidth + x0, rank, static_cast<std::size_t>(std::max(0, x1 - x0)));
  }
}

void StrokeRect(std::uint8_t* g, int x, int y, int w, int h, std::uint8_t rank) {
  if (w <= 0 || h <= 0) return;
  FillRect(g, x, y, w, 1, rank);
  FillRect(g, x, y + h - 1, w, 1, rank);
  FillRect(g, x, y, 1, h, rank);
  FillRect(g, x + w - 1, y, 1, h, rank);
}

void FillDither(std::uint8_t* g, int x, int y, int w, int h, std::uint8_t fg, std::uint8_t bg, int density16) {
  const int x0 = std::max(0, x);
  const int y0 = std::max(0, y);
  const int x1 = std::min(kDisplayWidth, x + w);
  const int y1 = std::min(kDisplayHeight, y + h);
  for (int yy = y0; yy < y1; ++yy) {
    for (int xx = x0; xx < x1; ++xx) {
      const std::uint8_t b = kBayer4x4[((yy & 3) << 2) | (xx & 3)];
      g[yy * kDisplayWidth + xx] = (b < density16) ? fg : bg;
    }
  }
}

void DrawMiniChar(std::uint8_t* g, int x, int y, char c, std::uint8_t rank) {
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
      {'+', 0b000'010'111'010'000}, {'%', 0b101'001'010'100'101},
  };
  if (c >= 'a' && c <= 'z') c = static_cast<char>(c - 'a' + 'A');
  for (const auto& e : kFont) {
    if (e.ch == c) {
      for (int r = 0; r < 5; ++r) {
        for (int col = 0; col < 3; ++col) {
          if ((e.bits >> (14 - (r * 3 + col))) & 1u) {
            const int xx = x + col;
            const int yy = y + r;
            if (xx >= 0 && xx < kDisplayWidth && yy >= 0 && yy < kDisplayHeight) {
              g[yy * kDisplayWidth + xx] = rank;
            }
          }
        }
      }
      return;
    }
  }
}

void DrawMiniText(std::uint8_t* g, int x, int y, const char* s, std::uint8_t rank) {
  while (*s) {
    DrawMiniChar(g, x, y, *s++, rank);
    x += 4;
  }
}

void DrawUtf8(std::uint8_t* g, int x, int y, const char* text, int maxW, std::uint8_t rank) {
  if (text == nullptr || text[0] == '\0' || maxW <= 0) return;
  std::array<std::uint8_t, C1PKG_TEXT_FRAME_BYTES> mask{};
  c1pkg_text(mask.data(), x, y, text, maxW, 1);
  const int y0 = std::max(0, y);
  const int y1 = std::min(kDisplayHeight, y + C1PKG_TEXT_HEIGHT);
  const int x0 = std::max(0, x);
  const int x1 = std::min(kDisplayWidth, x + maxW);
  for (int yy = y0; yy < y1; ++yy) {
    const int rowBase = (yy / 8) * C1PKG_TEXT_FRAME_WIDTH;
    const std::uint8_t bit = static_cast<std::uint8_t>(0x80u >> (yy & 7));
    for (int xx = x0; xx < x1; ++xx) {
      if ((mask[rowBase + xx] & bit) != 0) {
        g[yy * kDisplayWidth + xx] = rank;
      }
    }
  }
}

}  // namespace

std::uint8_t Rgb565ToGray32Rank(std::uint16_t px) {
  // Expand RGB565 -> 8-bit channels
  const int r = ((px >> 11) & 0x1fu) * 255 / 31;
  const int g = ((px >> 5) & 0x3fu) * 255 / 63;
  const int b = (px & 0x1fu) * 255 / 31;
  // Rec.601 luminance (0=black .. 255=white), then invert to e-ink rank (0=white .. 31=black).
  const int luma = (77 * r + 150 * g + 29 * b) >> 8;
  // Gentle contrast curve so near-white stays crisp white and near-black stays crisp black.
  if (luma >= 238) return 0;
  if (luma <= 18) return 31;
  return static_cast<std::uint8_t>(31 - ((luma - 18) * 31) / 220);
}

void ComposeGrooveFrame(std::uint8_t* gray32Out,
                        const Device::Display::FrameBufferView& fb240x135,
                        const HudState& hud) {
  std::memset(gray32Out, 0, kGray32Bytes);

  // 1. Left-top 240x135: Live CardenzaSynth Groovebox screen
  if (fb240x135.pixels != nullptr) {
    const int copyW = std::min(fb240x135.width, 240);
    const int copyH = std::min(fb240x135.height, 135);
    for (int y = 0; y < copyH; ++y) {
      const std::uint16_t* src = fb240x135.pixels + y * fb240x135.width;
      std::uint8_t* dst = gray32Out + y * kDisplayWidth;
      for (int x = 0; x < copyW; ++x) {
        dst[x] = Rgb565ToGray32Rank(src[x]);
      }
    }
  }

  // Crisp dividers separating the 240x135 screen from the C1-Slim side & bottom HUD
  FillRect(gray32Out, 240, 0, 1, 152, 31);
  FillRect(gray32Out, 0, 135, 240, 1, 31);

  // 2. Right 55x152 Sidebar (x=241..295): Layer badge + 4x4 Virtual GRID LEDs + Track/Vol/BPM
  FillRect(gray32Out, 241, 0, 55, 152, 0);

  // Layer pill [PAD] or [GRID]
  const bool gridLayer = (hud.layer == KeyLayer::Grid);
  FillRect(gray32Out, 244, 3, 49, 13, gridLayer ? 31 : 0);
  StrokeRect(gray32Out, 244, 3, 49, 13, 31);
  DrawMiniText(gray32Out, gridLayer ? 259 : 261, 7, gridLayer ? "GRID" : "PAD", gridLayer ? 0 : 31);

  // 4x4 Virtual GRID LED Matrix (Cardenza matrix cols 9..12, rows 0..3)
  DrawMiniText(gray32Out, 244, 20, "4X4 LED", 16);
  const int gx0 = 244;
  const int gy0 = 28;
  const int cell = 11;
  const int gap = 2;
  for (std::size_t r = 0; r < 4; ++r) {
    for (std::size_t c = 0; c < 4; ++c) {
      const int x = gx0 + static_cast<int>(c) * (cell + gap);
      const int y = gy0 + static_cast<int>(r) * (cell + gap);
      const std::uint8_t led = Device::LED::Brightness(r, 9 + c);
      if (led >= 12) {
        FillRect(gray32Out, x, y, cell, cell, 31);
      } else if (led >= 3) {
        FillDither(gray32Out, x, y, cell, cell, 31, 0, 7);
      } else {
        FillRect(gray32Out, x, y, cell, cell, 0);
      }
      StrokeRect(gray32Out, x, y, cell, cell, 31);
    }
  }

  // Track indicators T1..T4
  for (int t = 0; t < 4; ++t) {
    const int tx = 244 + t * 12;
    const bool act = (t == hud.activeTrack);
    FillRect(gray32Out, tx, 82, 11, 10, act ? 31 : 0);
    StrokeRect(gray32Out, tx, 82, 11, 10, 31);
    char tl[3] = {'T', static_cast<char>('1' + t), '\0'};
    DrawMiniText(gray32Out, tx + 2, 85, tl, act ? 0 : 31);
  }

  // Transport, BPM, Volume, EPD mode
  char buf[24];
  std::snprintf(buf, sizeof(buf), "%s %d", hud.playing ? "PLY" : "STP", hud.bpm);
  DrawMiniText(gray32Out, 244, 97, buf, 31);
  const int volPct = (static_cast<int>(hud.masterVolume) * 100) / Device::Audio::kMaxOutputVolume;
  std::snprintf(buf, sizeof(buf), "V:%d%%", volPct);
  DrawMiniText(gray32Out, 244, 106, buf, 31);
  std::snprintf(buf, sizeof(buf), "E:%s", hud.epdModeLabel ? hud.epdModeLabel : "BW");
  DrawMiniText(gray32Out, 244, 115, buf, 16);

  // Quick reminder at bottom of sidebar
  DrawMiniText(gray32Out, 244, 127, "S+G:BOX", 16);
  DrawMiniText(gray32Out, 244, 135, "S+N:IME", 16);
  DrawMiniText(gray32Out, 244, 143, "S+H:HLP", 16);

  // 3. Bottom 240x16 Bar (y=136..151): Compact 8-col virtual PAD LEDs + Chinese project title / hints
  FillRect(gray32Out, 0, 136, 240, 16, 0);
  // 8-column Pad LED mini bar (x=3..67) reflecting Cardenza cols 1..8
  for (std::size_t c = 0; c < 8; ++c) {
    std::uint8_t peak = 0;
    for (std::size_t r = 0; r < 4; ++r) {
      peak = std::max(peak, Device::LED::Brightness(r, 1 + c));
    }
    const int px = 3 + static_cast<int>(c) * 8;
    if (peak >= 12) {
      FillRect(gray32Out, px, 139, 6, 10, 31);
    } else if (peak >= 3) {
      FillDither(gray32Out, px, 139, 6, 10, 31, 0, 7);
    } else {
      StrokeRect(gray32Out, px, 139, 6, 10, 20);
    }
  }

  // Project UTF-8 Chinese title or concise layer hint
  if (!hud.projectTitleUtf8.empty()) {
    DrawUtf8(gray32Out, 70, 136, hud.projectTitleUtf8.c_str(), 168, 31);
  } else {
    const char* hint = gridLayer ? "步进格模式 · →切演奏  P菜单" : "演奏模式 · →切16步  P菜单";
    DrawUtf8(gray32Out, 70, 136, hint, 168, 31);
  }

  if (hud.showHelp) {
    DrawHelpOverlay(gray32Out);
  } else if (hud.naming.open) {
    DrawNamingAndImeOverlay(gray32Out, hud.naming, hud.ime);
  } else if (!hud.toastUtf8.empty()) {
    DrawToastBanner(gray32Out, hud.toastUtf8);
  }
}

void DrawNamingAndImeOverlay(std::uint8_t* gray32Out,
                             const NamingDialogState& dialog,
                             const ImeBridge* ime) {
  // Centered modal box (x=10..285, y=18..138)
  const int bx = 10, by = 18, bw = 276, bh = 120;
  FillRect(gray32Out, bx + 2, by + 2, bw, bh, 20);  // drop shadow
  FillRect(gray32Out, bx, by, bw, bh, 0);
  StrokeRect(gray32Out, bx, by, bw, bh, 31);
  StrokeRect(gray32Out, bx + 1, by + 1, bw - 2, bh - 2, 31);

  // Header bar
  FillRect(gray32Out, bx + 2, by + 2, bw - 4, 18, 31);
  const char* title = dialog.titleUtf8.empty() ? "命名工程 (支持中文拼音)" : dialog.titleUtf8.c_str();
  DrawUtf8(gray32Out, bx + 6, by + 3, title, 210, 0);
  const char* modeBadge = (ime && ime->IsConnected()) ? (ime->IsChinese() ? "[中]" : "[EN]") : "[ASC]";
  DrawUtf8(gray32Out, bx + bw - 46, by + 3, modeBadge, 42, 0);

  // Text input box
  const int ix = bx + 8, iy = by + 26, iw = bw - 16, ih = 22;
  FillRect(gray32Out, ix, iy, iw, ih, 0);
  StrokeRect(gray32Out, ix, iy, iw, ih, 31);
  std::string displayBuf = dialog.bufferUtf8 + "_";
  DrawUtf8(gray32Out, ix + 4, iy + 3, displayBuf.c_str(), iw - 8, 31);

  // IME Preedit + 5-candidate strip (uses C1ancher's adaptive c1_ime_layout_candidates!)
  const int py = by + 54;
  if (ime != nullptr && ime->IsConnected()) {
    const struct c1_ime_response& view = ime->View();
    if (view.preedit[0] != '\0') {
      char fitted[128];
      c1_ime_fit_preedit(fitted, sizeof(fitted), view.preedit, static_cast<unsigned int>(iw - 12));
      DrawUtf8(gray32Out, ix + 2, py, fitted, iw - 4, 31);
    } else if (ime->AtLimit()) {
      DrawUtf8(gray32Out, ix + 2, py, "组字已达上限, 请选词或退格", iw - 4, 31);
    } else {
      DrawUtf8(gray32Out, ix + 2, py, "Shift+空格切换中英 · Enter确认", iw - 4, 16);
    }

    const int cy = by + 74;
    FillRect(gray32Out, ix, cy, iw, 20, 0);
    StrokeRect(gray32Out, ix, cy, iw, 20, 20);
    if (view.candidate_count > 0) {
      c1_ime_candidate_layout layout {};
      c1_ime_layout_candidates(&view, static_cast<unsigned int>(ix + 2),
                               static_cast<unsigned int>(iw - 4), true, &layout);
      for (unsigned int i = 0; i < layout.count && i < C1_IME_MAX_CANDIDATES; ++i) {
        const bool hi = (i == view.highlighted_candidate);
        const int sx = static_cast<int>(layout.slots[i].x);
        const int sw = static_cast<int>(layout.slots[i].box_width);
        if (hi) {
          FillRect(gray32Out, sx, cy + 1, sw, 18, 31);
        }
        char label[160];
        std::snprintf(label, sizeof(label), "%u%s", i + 1u, view.candidates[i]);
        DrawUtf8(gray32Out, static_cast<int>(layout.slots[i].text_x), cy + 2, label,
                 static_cast<int>(layout.slots[i].text_width), hi ? 0 : 31);
      }
    }
  } else {
    DrawUtf8(gray32Out, ix + 2, py, "输入法未就绪, 当前英文直出", iw - 4, 16);
  }

  // Footer tips
  DrawUtf8(gray32Out, bx + 8, by + bh - 20, "←→选词  音量翻页  OK上屏/确认  返回取消", bw - 16, 31);
}

void DrawHelpOverlay(std::uint8_t* gray32Out) {
  FillRect(gray32Out, 4, 4, kDisplayWidth - 8, kDisplayHeight - 8, 0);
  StrokeRect(gray32Out, 4, 4, kDisplayWidth - 8, kDisplayHeight - 8, 31);
  FillRect(gray32Out, 6, 6, kDisplayWidth - 12, 18, 31);
  DrawUtf8(gray32Out, 10, 7, "CardenzaSynth C1-Slim 按键速查", 270, 0);

  const char* lines[] = {
      "空格:播放/暂停  OK/Enter:确认  ↑↓:加减参数",
      "返回:切场景(音色/音序/磁带)  ←:翻页  →/L:切层",
      "演奏层: Q-I/A-K/Z-DEL 弹琴打鼓  P:菜单  O:Ctrl",
      "步进层: Q-I(1-8) A-K(9-16)点格  Z-DEL同时弹音",
      "Shift+G:八音盒引导  Shift+N:中文命名  Shift+S:设置",
      "Shift+E:导出WAV到Music  Shift+M:刷新  Home:退出",
  };
  for (int i = 0; i < 6; ++i) {
    DrawUtf8(gray32Out, 10, 28 + i * 18, lines[i], kDisplayWidth - 20, 31);
  }
  DrawUtf8(gray32Out, 10, 134, "按任意键关闭帮助", 200, 16);
}

void DrawToastBanner(std::uint8_t* gray32Out, const std::string& toastUtf8) {
  if (toastUtf8.empty()) return;
  const int bx = 14, by = 104, bw = 268, bh = 24;
  FillRect(gray32Out, bx + 2, by + 2, bw, bh, 20);
  FillRect(gray32Out, bx, by, bw, bh, 31);
  StrokeRect(gray32Out, bx, by, bw, bh, 0);
  DrawUtf8(gray32Out, bx + 8, by + 4, toastUtf8.c_str(), bw - 16, 0);
}

}  // namespace c1
