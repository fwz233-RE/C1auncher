#pragma once

#include <cstddef>
#include <cstdint>
#include <vector>

namespace c1 {

enum class KeyLayer : std::uint8_t {
  Pad = 0,   // Performance pads on Q..I / A..K / Z..M,.
  Grid = 1,  // 16-step sequencer & 4x4 menu tiles on Q..I (1..8) + A..K (9..16), Z..M,. stays live pads
};

struct RawKeyEvent {
  std::uint16_t code = 0;  // Linux input event code (KEY_*)
  bool down = false;
  bool repeat = false;
  bool reset = false;
};

struct MatrixMapping {
  bool valid = false;
  std::size_t row = 0;
  std::size_t col = 0;
};

// Linux evdev reader for C1-Slim:
// - /dev/input/event0 (matrix keypad): exclusive EVIOCGRAB
// - /dev/input/event1 (gpio_keys): shared (never grabbed, ignores KEY_POWER/KEY_WAKEUP)
class InputReader {
public:
  InputReader() = default;
  ~InputReader();

  bool Open();
  void Close();
  bool IsOpen() const { return !fds_.empty(); }

  // Return fds for poll() integration in main event loop.
  const std::vector<int>& Fds() const { return fds_; }

  // Drain all currently available key events without blocking.
  void DrainEvents(std::vector<RawKeyEvent>& out);

private:
  std::vector<int> fds_;
  std::vector<bool> dropped_;
};

// Pure mapping helpers (host-testable without Linux hardware).
bool IsSystemPowerKey(std::uint16_t code);

// Map a C1-Slim physical evdev keycode to Cardenza's 4x14 matrix key under `layer`.
MatrixMapping MapKeyToCardenzaMatrix(std::uint16_t code, KeyLayer layer, bool shiftHeld);

// Convert a C1-Slim physical keycode into an X11 keysym for c1_ime_client.
// Returns 0 if the key does not correspond to an IME keysym.
std::uint32_t KeyCodeToImeKeysym(std::uint16_t code, bool shiftHeld);

// Map Q..I (0..7) and A..K (8..15) to 0..15 step index for the Music Box Guide, or -1.
int KeyCodeToStep16(std::uint16_t code);

// Map Z X C V B N M . to 0..7 pitch row for the Music Box Guide, or -1.
int KeyCodeToPitch8(std::uint16_t code);

}  // namespace c1
