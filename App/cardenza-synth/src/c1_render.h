#pragma once

#include <cstdint>
#include <string>

#include "Devices/Device.h"
#include "c1_epd.h"
#include "c1_ime.h"
#include "c1_input.h"
#include "c1_music_box.h"

namespace c1 {

struct NamingDialogState {
  bool open = false;
  std::string titleUtf8;
  std::string bufferUtf8;
  std::string targetAsciiKey;
  bool syncToCardenzaModal = false;
};

struct HudState {
  KeyLayer layer = KeyLayer::Pad;
  const char* epdModeLabel = "BW";
  std::uint8_t masterVolume = 85;
  int bpm = 120;
  bool playing = false;
  int activeTrack = 0;  // 0..3
  std::string projectTitleUtf8;
  std::string toastUtf8;
  bool showHelp = false;
  NamingDialogState naming{};
  const ImeBridge* ime = nullptr;
};

// Convert a single RGB565 pixel to 0..31 grayscale rank (0 = pure white, 31 = pure black)
// with subtle e-ink contrast boost so dark/light text stays razor sharp.
std::uint8_t Rgb565ToGray32Rank(std::uint16_t px);

// Composite the full 296x152 Gray32 frame for either the Music Box Guide or the Groovebox.
void ComposeGrooveFrame(std::uint8_t* gray32Out,
                        const Device::Display::FrameBufferView& fb240x135,
                        const HudState& hud);

// Draw the Chinese IME naming dialog & candidate bar onto an existing 296x152 Gray32 frame.
void DrawNamingAndImeOverlay(std::uint8_t* gray32Out,
                             const NamingDialogState& dialog,
                             const ImeBridge* ime);

// Draw the full-screen Chinese keymap help overlay.
void DrawHelpOverlay(std::uint8_t* gray32Out);

// Draw a concise centered status toast banner (e.g. WAV export result).
void DrawToastBanner(std::uint8_t* gray32Out, const std::string& toastUtf8);

}  // namespace c1
