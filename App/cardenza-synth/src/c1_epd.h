#pragma once

#include <array>
#include <cstddef>
#include <cstdint>
#include <string>

namespace c1 {

constexpr int kDisplayWidth = 296;
constexpr int kDisplayHeight = 152;
constexpr std::size_t kGray32Bytes = kDisplayWidth * kDisplayHeight;      // 44992 bytes (0=white..31=black)
constexpr std::size_t kBwFrameBytes = kDisplayWidth * (kDisplayHeight / 8);  // 5624 bytes

enum class EpdMode : std::uint8_t {
  Auto = 0,     // Fast BW during motion/interaction, Static Gray32 on demand if supported
  FastBW = 1,   // Always differential fast BW (lowest CPU on single-core X1600)
  Gray32 = 2,   // Static 32-grayscale refreshes when screen settles
  Dynamic = 3,  // Dynamic grayscale streaming (throttled ~10fps, requires response table)
};

// Convert a 296x152 32-level grayscale image (0=white..31=black) into C1-Slim's
// 5624-byte 1-bit strip format using 4x4 Bayer ordered dithering.
void ConvertGray32ToBw(const std::uint8_t* gray32, std::uint8_t* bwOut);

// Write a 296x152 Gray32 buffer as a standard grayscale PNG (zero external deps).
bool WriteGray32Png(const std::string& path, const std::uint8_t* gray32);

// Unified C1-Slim display output:
// 1. Tries `C1ancher epd session` (32-gray / fast-BW / dynamic-gray + lease handoff).
// 2. Automatically falls back to `/dev/epaper_lcd` (Bayer-dithered fast/full BW) on
//    QEMU simulator or pre-2.10.0 C1ancher kernels.
class EpdDisplay {
public:
  EpdDisplay() = default;
  ~EpdDisplay();

  bool Open(EpdMode mode = EpdMode::Auto);
  void Close();

  bool IsOpen() const { return open_; }
  bool UsingSession() const { return sessionPid_ > 0; }
  bool HasDynamicTable() const { return hasResponseTable_; }
  EpdMode Mode() const { return mode_; }
  void CycleMode();
  const char* ModeLabel() const;

  // Submit a 296x152 Gray32 frame; skips unchanged frames unless `forceFull` is true.
  bool Present(const std::uint8_t* gray32, bool preferGray32 = false, bool forceFull = false);

private:
  bool AcquireLease();
  void ReleaseLease();
  bool ProbeEpdSession(const std::string& binPath) const;
  bool OpenSession(const std::string& binPath, const std::string& responseTablePath);
  bool SessionRoundTrip(std::uint16_t op, std::uint16_t flags, std::uint32_t arg0,
                        const std::uint8_t* payload, std::size_t payloadLen);
  void EndDynamicIfActive();

  bool open_ = false;
  EpdMode mode_ = EpdMode::Auto;
  bool hasResponseTable_ = false;
  bool dynamicActive_ = false;

  // C1ancher epd session subprocess
  int sessionPid_ = -1;
  int sessionStdin_ = -1;
  int sessionStdout_ = -1;

  // Fallback /dev/epaper_lcd
  bool hasEpaperDev_ = false;
  int leaseFd_ = -1;
  bool leaseOwned_ = false;

  bool hasLastBw_ = false;
  bool hasLastGray_ = false;
  std::array<std::uint8_t, kBwFrameBytes> lastBw_{};
  std::array<std::uint8_t, kGray32Bytes> lastGray_{};
};

}  // namespace c1
