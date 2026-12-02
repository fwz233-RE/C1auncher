#include "c1_input.h"

#include <cstring>
#include <errno.h>
#include <fcntl.h>
#include <linux/input.h>
#include <sys/ioctl.h>
#include <unistd.h>

extern "C" {
#include "c1_ime_client.h"
}

namespace c1 {

namespace {

// Linux evdev constants (explicitly defined as fallback if headers differ).
constexpr std::uint16_t kKeyEsc = 1;
constexpr std::uint16_t kKeyBackspace = 14;
constexpr std::uint16_t kKeyTab = 15;
constexpr std::uint16_t kKeyEnter = 28;
constexpr std::uint16_t kKeyLeftShift = 42;
constexpr std::uint16_t kKeyRightShift = 54;
constexpr std::uint16_t kKeySpace = 57;
constexpr std::uint16_t kKeyHome = 102;
constexpr std::uint16_t kKeyUp = 103;
constexpr std::uint16_t kKeyLeft = 105;
constexpr std::uint16_t kKeyRight = 106;
constexpr std::uint16_t kKeyDown = 108;
constexpr std::uint16_t kKeyDelete = 111;
constexpr std::uint16_t kKeyVolDown = 114;
constexpr std::uint16_t kKeyVolUp = 115;
constexpr std::uint16_t kKeyPower = 116;
constexpr std::uint16_t kKeyWakeup = 143;
constexpr std::uint16_t kKeyBack = 158;
constexpr std::uint16_t kKeyOk = 352;

}  // namespace

InputReader::~InputReader() {
  Close();
}

bool InputReader::Open() {
  Close();
  struct DevSpec {
    const char* path;
    bool exclusive;
  };
  const DevSpec specs[] = {
      {"/dev/input/event0", true},   // matrix keypad
      {"/dev/input/event1", false},  // gpio_keys (shared with core for power key)
  };
  for (const auto& spec : specs) {
    const int fd = open(spec.path, O_RDONLY | O_NONBLOCK | O_CLOEXEC);
    if (fd < 0) continue;
    if (spec.exclusive) {
      int grab = 1;
      if (ioctl(fd, EVIOCGRAB, &grab) != 0) {
        close(fd);
        Close();
        return false;
      }
    }
    fds_.push_back(fd);
    dropped_.push_back(false);
  }
  return !fds_.empty();
}

void InputReader::Close() {
  for (int fd : fds_) {
    close(fd);
  }
  fds_.clear();
  dropped_.clear();
}

void InputReader::DrainEvents(std::vector<RawKeyEvent>& out) {
  struct input_event evs[32];
  for (std::size_t i = 0; i < fds_.size(); ++i) {
    for (;;) {
      const ssize_t n = read(fds_[i], evs, sizeof(evs));
      if (n <= 0) {
        if (n < 0 && errno == EINTR) continue;
        break;
      }
      const std::size_t count = static_cast<std::size_t>(n) / sizeof(struct input_event);
      for (std::size_t j = 0; j < count; ++j) {
        const auto& ev = evs[j];
        if (ev.type == EV_SYN && ev.code == SYN_DROPPED) {
          dropped_[i] = true;
          out.push_back(RawKeyEvent{0, false, false, true});
          continue;
        }
        if (dropped_[i]) {
          if (ev.type == EV_SYN && ev.code == SYN_REPORT) dropped_[i] = false;
          continue;
        }
        if (ev.type != EV_KEY) continue;
        if (IsSystemPowerKey(ev.code)) continue;
        if (ev.value == 0 || ev.value == 1 || ev.value == 2) {
          out.push_back(RawKeyEvent{ev.code, ev.value != 0, ev.value == 2, false});
        }
      }
    }
  }
}

bool IsSystemPowerKey(std::uint16_t code) {
  return code == kKeyPower || code == kKeyWakeup;
}

int KeyCodeToStep16(std::uint16_t code) {
  // Q W E R T Y U I -> 0..7
  if (code >= 16 && code <= 23) return static_cast<int>(code - 16);
  // A S D F G H J K -> 8..15
  if (code >= 30 && code <= 37) return static_cast<int>(8 + (code - 30));
  return -1;
}

int KeyCodeToPitch8(std::uint16_t code) {
  // C1-Slim bottom letter row has 8 physical keys: Z X C V B N M DEL (44..50, 111);
  // '.' (52) is also accepted for external keyboards and simulator.
  if (code >= 44 && code <= 50) return static_cast<int>(code - 44);
  if (code == kKeyDelete || code == 52) return 7;
  return -1;
}

MatrixMapping MapKeyToCardenzaMatrix(std::uint16_t code, KeyLayer layer, bool shiftHeld) {
  // Edge controls (always consistent across layers):
  // Col 0: Row 0=ESC, Row 1=TAB, Row 2=FN, Row 3=CTRL
  // Col 13: Row 0=ADD(+), Row 1=SUB(-), Row 2=ENTER, Row 3=PLAY
  switch (code) {
    case kKeyBack:
    case kKeyEsc:
      return {true, 0, 0};  // ESC
    case kKeyLeft:
    case kKeyTab:
      return {true, 1, 0};  // TAB (next page / track cycle)
    case kKeyUp:
      return {true, 0, 13};  // ADD (+)
    case kKeyDown:
      return {true, 1, 13};  // SUB (-)
    case kKeyEnter:
    case kKeyOk:
      return {true, 2, 13};  // ENTER
    case kKeySpace:
      return {true, 3, 13};  // PLAY
    case 24:  // O -> CTRL
      return {true, 3, 0};
    case 25:  // P -> FN (opens context menu / secondary action)
      return {true, 2, 0};
    default:
      break;
  }

  // Shift + 1..4 (Q/W/E/R) -> quick select tracks or SETUP (ESC+Grid)
  if (shiftHeld) {
    if (code == 16) return {true, 0, 9};   // Grid 0
    if (code == 17) return {true, 0, 10};  // Grid 1
    if (code == 18) return {true, 0, 11};  // Grid 2
    if (code == 19) return {true, 0, 12};  // Grid 3
  }

  // Bottom row Z X C V B N M . -> ALWAYS Pad Row 3 (Cols 1..8) in GRID mode,
  // or Pad Row 2 (black keys / drums) in PAD mode so you can hold notes while tapping steps!
  if (const int p = KeyCodeToPitch8(code); p >= 0) {
    const std::size_t padRow = (layer == KeyLayer::Grid) ? 3u : 2u;
    return {true, padRow, static_cast<std::size_t>(1 + p)};
  }

  if (layer == KeyLayer::Grid) {
    // Q..I -> Grid steps 1..8 (rows 0..1, cols 9..12)
    // A..K -> Grid steps 9..16 (rows 2..3, cols 9..12)
    if (const int step = KeyCodeToStep16(code); step >= 0) {
      return {true, static_cast<std::size_t>(step / 4), static_cast<std::size_t>(9 + (step % 4))};
    }
  } else {
    // PAD layer:
    // Q..I -> Pad Row 1 (upper octave white keys / drum row 1), Cols 1..8
    // A..K -> Pad Row 3 (lower octave white keys / drum row 3), Cols 1..8
    if (code >= 16 && code <= 23) {
      return {true, 1u, static_cast<std::size_t>(1 + (code - 16))};
    }
    if (code >= 30 && code <= 37) {
      return {true, 3u, static_cast<std::size_t>(1 + (code - 30))};
    }
  }

  return {false, 0, 0};
}

std::uint32_t KeyCodeToImeKeysym(std::uint16_t code, bool shiftHeld) {
  switch (code) {
    case kKeyBackspace:
      return C1_IME_KEY_BACKSPACE;
    case kKeyDelete:
      return shiftHeld ? 0xffffu : C1_IME_KEY_BACKSPACE;
    case kKeyEnter:
    case kKeyOk:
      return C1_IME_KEY_RETURN;
    case kKeyBack:
    case kKeyEsc:
      return C1_IME_KEY_ESCAPE;
    case kKeyLeft:
      return C1_IME_KEY_LEFT;
    case kKeyRight:
      return C1_IME_KEY_RIGHT;
    case kKeyUp:
      return C1_IME_KEY_UP;
    case kKeyDown:
      return C1_IME_KEY_DOWN;
    case kKeyVolDown:
      return C1_IME_KEY_PAGE_UP;
    case kKeyVolUp:
      return C1_IME_KEY_PAGE_DOWN;
    case kKeySpace:
      return C1_IME_KEY_SPACE;
    case 52:  // '.'
      return shiftHeld ? '>' : '.';
    case 12:  // '-'
      return shiftHeld ? '_' : '-';
    default:
      break;
  }

  // Number row 1..0 (external keyboard / simulator)
  if (code >= 2 && code <= 11) {
    static constexpr char kDigits[] = "1234567890";
    return static_cast<std::uint32_t>(kDigits[code - 2]);
  }

  // Q..P (16..25): Shift+Q..T act as digits 1..5 on C1-Slim for candidate selection
  if (code >= 16 && code <= 25) {
    static constexpr char kRow1[] = "qwertyuiop";
    static constexpr char kRow1Shift[] = "1234567890";
    return static_cast<std::uint32_t>(shiftHeld ? kRow1Shift[code - 16] : kRow1[code - 16]);
  }
  if (code >= 30 && code <= 38) {
    static constexpr char kRow2[] = "asdfghjkl";
    const char c = kRow2[code - 30];
    return static_cast<std::uint32_t>(shiftHeld ? (c - 'a' + 'A') : c);
  }
  if (code >= 44 && code <= 50) {
    static constexpr char kRow3[] = "zxcvbnm";
    const char c = kRow3[code - 44];
    return static_cast<std::uint32_t>(shiftHeld ? (c - 'a' + 'A') : c);
  }
  return 0;
}

}  // namespace c1
