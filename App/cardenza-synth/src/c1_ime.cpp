#include "c1_ime.h"

#include "c1_input.h"

#include <cstdlib>
#include <cstring>
#include <errno.h>
#include <poll.h>

namespace c1 {

namespace {

constexpr std::uint16_t kKeyEnter = 28;
constexpr std::uint16_t kKeySpace = 57;
constexpr std::uint16_t kKeyLeft = 105;
constexpr std::uint16_t kKeyRight = 106;
constexpr std::uint16_t kKeyVolDown = 114;
constexpr std::uint16_t kKeyVolUp = 115;
constexpr std::uint16_t kKeyBack = 158;
constexpr std::uint16_t kKeyEsc = 1;
constexpr std::uint16_t kKeyOk = 352;
constexpr std::uint16_t kKeyBackspace = 14;
constexpr std::uint16_t kKeyDelete = 111;

}  // namespace

ImeBridge::ImeBridge() : client_(C1_IME_CLIENT_INIT) {
  std::memset(&view_, 0, sizeof(view_));
}

ImeBridge::~ImeBridge() {
  Blur();
}

void ImeBridge::ClearComposition() {
  std::memset(&view_, 0, sizeof(view_));
  limitNotice_ = false;
}

void ImeBridge::FailClosed() {
  c1_ime_close(&client_);
  ready_ = false;
  chinese_ = false;
  ClearComposition();
}

bool ImeBridge::SendSync(const struct c1_ime_request& req, struct c1_ime_response& out, int timeoutMs) {
  if (client_.fd < 0) return false;
  const int sent = c1_ime_send(&client_, &req);
  if (sent != 1) {
    if (sent == -1) FailClosed();
    return false;
  }
  struct pollfd pfd {};
  pfd.fd = c1_ime_client_fd(&client_);
  pfd.events = POLLIN;
  const int pr = poll(&pfd, 1, timeoutMs);
  if (pr != 1 || (pfd.revents & (POLLERR | POLLHUP | POLLNVAL)) != 0) {
    FailClosed();
    return false;
  }
  const int rc = c1_ime_receive(&client_, &out);
  if (rc != 1) {
    FailClosed();
    return false;
  }
  return true;
}

bool ImeBridge::Focus(const char* socketPath, bool startChinese) {
  Blur();
  focused_ = true;

  const char* path = socketPath;
  if (path == nullptr || path[0] == '\0') {
    const char* env = std::getenv("C1_IME_SOCKET");
    path = (env != nullptr && env[0] != '\0') ? env : nullptr;
  }

  if (c1_ime_connect(&client_, path) != 0) {
    ready_ = false;
    chinese_ = false;
    return false;
  }

  struct c1_ime_request req {C1_IME_OP_STATUS, 0, 0, 0};
  struct c1_ime_response res {};
  if (!SendSync(req, res, 1500) || (res.flags & C1_IME_READY) == 0) {
    FailClosed();
    return false;
  }
  ready_ = true;
  chinese_ = (res.flags & C1_IME_CHINESE) != 0;

  if (startChinese && !chinese_) {
    struct c1_ime_request modeReq {C1_IME_OP_MODE, 0, 0, C1_IME_MODE_CHINESE};
    struct c1_ime_response modeRes {};
    if (SendSync(modeReq, modeRes, 500)) {
      chinese_ = (modeRes.flags & C1_IME_CHINESE) != 0;
    }
  }
  return ready_;
}

void ImeBridge::Blur() {
  c1_ime_close(&client_);
  focused_ = false;
  ready_ = false;
  chinese_ = false;
  ClearComposition();
}

void ImeBridge::ToggleMode() {
  if (!focused_) return;
  if (!IsConnected()) {
    (void)Focus(nullptr, true);
    return;
  }
  struct c1_ime_request req {C1_IME_OP_MODE, 0, 0, chinese_ ? C1_IME_MODE_ENGLISH : C1_IME_MODE_CHINESE};
  struct c1_ime_response res {};
  if (SendSync(req, res, 400)) {
    chinese_ = (res.flags & C1_IME_CHINESE) != 0;
    view_ = res;
    view_.highlighted_candidate = 0;
    limitNotice_ = false;
  }
}

ImeAction ImeBridge::PollReadable() {
  ImeAction act;
  if (client_.fd < 0) return act;
  struct c1_ime_response res {};
  const int rc = c1_ime_receive(&client_, &res);
  if (rc == 1) {
    view_ = res;
    view_.highlighted_candidate = 0;
    chinese_ = (res.flags & C1_IME_CHINESE) != 0;
    limitNotice_ = (res.status == C1_IME_STATUS_LIMIT);
    if (res.commit[0] != '\0') act.committedUtf8 = res.commit;
    act.viewChanged = true;
  } else if (rc < 0) {
    FailClosed();
    act.viewChanged = true;
  }
  return act;
}

ImeAction ImeBridge::HandleKeyDown(std::uint16_t code, bool shiftHeld) {
  ImeAction act;
  if (!focused_) return act;

  // Shift + Space toggles Chinese/English mode (matches C1ancher terminal & desktop).
  if (code == kKeySpace && shiftHeld) {
    ToggleMode();
    act.consumed = true;
    act.viewChanged = true;
    return act;
  }

  const bool composing = IsComposing();

  // Local candidate navigation while composing (does not consume wire sequence).
  if (IsConnected() && composing) {
    if (code == kKeyLeft) {
      if (view_.highlighted_candidate > 0) {
        view_.highlighted_candidate -= 1;
        act.viewChanged = true;
      }
      act.consumed = true;
      return act;
    }
    if (code == kKeyRight) {
      if (view_.candidate_count > 0 && view_.highlighted_candidate + 1 < view_.candidate_count) {
        view_.highlighted_candidate += 1;
        act.viewChanged = true;
      }
      act.consumed = true;
      return act;
    }
    if (code == kKeyVolDown || code == kKeyVolUp) {
      struct c1_ime_request req {
          C1_IME_OP_PAGE, 0, 0, code == kKeyVolUp ? C1_IME_PAGE_NEXT : C1_IME_PAGE_PREVIOUS};
      struct c1_ime_response res {};
      if (SendSync(req, res, 400)) {
        view_ = res;
        view_.highlighted_candidate = 0;
        limitNotice_ = (res.status == C1_IME_STATUS_LIMIT);
        if (res.commit[0] != '\0') act.committedUtf8 = res.commit;
      }
      act.consumed = true;
      act.viewChanged = true;
      return act;
    }
    if (code == kKeyBack || code == kKeyEsc) {
      struct c1_ime_request req {C1_IME_OP_CANCEL, 0, 0, 0};
      struct c1_ime_response res {};
      if (SendSync(req, res, 400)) {
        view_ = res;
        view_.highlighted_candidate = 0;
        limitNotice_ = false;
      }
      act.consumed = true;
      act.viewChanged = true;
      return act;
    }
    if (code == kKeyOk || code == kKeyEnter || code == kKeySpace) {
      if (view_.candidate_count > 0) {
        const std::uint32_t idx =
            view_.highlighted_candidate < view_.candidate_count ? view_.highlighted_candidate : 0u;
        struct c1_ime_request req {C1_IME_OP_SELECT, 0, 0, idx};
        struct c1_ime_response res {};
        if (SendSync(req, res, 400)) {
          view_ = res;
          view_.highlighted_candidate = 0;
          limitNotice_ = (res.status == C1_IME_STATUS_LIMIT);
          if (res.commit[0] != '\0') act.committedUtf8 = res.commit;
        }
        act.consumed = true;
        act.viewChanged = true;
        return act;
      }
    }
    // Shift + Q..T (1..5) direct candidate pick
    if (shiftHeld && code >= 16 && code <= 20) {
      const std::uint32_t idx = static_cast<std::uint32_t>(code - 16);
      if (idx < view_.candidate_count) {
        struct c1_ime_request req {C1_IME_OP_SELECT, 0, 0, idx};
        struct c1_ime_response res {};
        if (SendSync(req, res, 400)) {
          view_ = res;
          view_.highlighted_candidate = 0;
          limitNotice_ = (res.status == C1_IME_STATUS_LIMIT);
          if (res.commit[0] != '\0') act.committedUtf8 = res.commit;
        }
        act.consumed = true;
        act.viewChanged = true;
        return act;
      }
    }
  }

  // When not composing: Enter/OK confirms the text box, Back/Esc cancels it.
  if (!composing) {
    if (code == kKeyOk || code == kKeyEnter) {
      act.consumed = true;
      act.confirmed = true;
      return act;
    }
    if (code == kKeyBack || code == kKeyEsc) {
      act.consumed = true;
      act.cancelled = true;
      return act;
    }
  }

  const std::uint32_t keysym = KeyCodeToImeKeysym(code, shiftHeld);
  if (keysym == 0) return act;

  // Forward to Rime service when connected & in Chinese mode (or currently composing).
  if (IsConnected() && (chinese_ || composing)) {
    const std::uint32_t mods = shiftHeld ? C1_IME_MOD_SHIFT : 0u;
    struct c1_ime_request req {C1_IME_OP_KEY, keysym, mods, 0};
    struct c1_ime_response res {};
    if (!SendSync(req, res, 400)) {
      // Fail-closed: DO NOT replay this in-flight key!
      act.consumed = true;
      act.viewChanged = true;
      return act;
    }
    view_ = res;
    view_.highlighted_candidate = 0;
    chinese_ = (res.flags & C1_IME_CHINESE) != 0;
    limitNotice_ = (res.status == C1_IME_STATUS_LIMIT);
    if (res.commit[0] != '\0') act.committedUtf8 = res.commit;
    act.viewChanged = true;
    if ((res.flags & C1_IME_CONSUMED) != 0) {
      act.consumed = true;
      return act;
    }
  }

  // English fallback / unconsumed key -> direct ASCII character or backspace.
  if (code == kKeyBackspace || code == kKeyDelete) {
    act.consumed = false;
    return act;
  }
  if (keysym >= 0x20u && keysym < 0x7fu) {
    act.committedUtf8.push_back(static_cast<char>(keysym));
    act.consumed = true;
    act.viewChanged = true;
    return act;
  }
  return act;
}

}  // namespace c1
