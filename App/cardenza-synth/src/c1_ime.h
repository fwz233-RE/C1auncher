#pragma once

#include <cstdint>
#include <string>

extern "C" {
#include "c1_ime_client.h"
}

namespace c1 {

struct ImeAction {
  bool consumed = false;
  bool confirmed = false;
  bool cancelled = false;
  bool viewChanged = false;
  std::string committedUtf8;
};

// Focused C1-Slim Chinese Pinyin IME bridge around term-ime/integration/c1_ime_client.h.
// Strictly follows docs/ime-sdk.md:
// - Connects ONLY when text input gains focus; closes immediately on blur/exit.
// - Never replays ambiguous in-flight keys after transport error (fail-closed).
// - Keeps connection alive on C1_IME_STATUS_LIMIT so user can commit/backspace/cancel.
class ImeBridge {
public:
  ImeBridge();
  ~ImeBridge();

  // Connect to /run/c1-ime/socket (or C1_IME_SOCKET) and verify C1_IME_READY.
  // Safe if service is absent: falls back cleanly to English ASCII input.
  bool Focus(const char* socketPath = nullptr, bool startChinese = true);

  // Immediately close connection and discard composition state.
  void Blur();

  bool IsFocused() const { return focused_; }
  bool IsConnected() const { return client_.fd >= 0 && ready_; }
  bool IsChinese() const { return chinese_; }
  bool IsComposing() const { return (view_.flags & C1_IME_COMPOSING) != 0 || view_.preedit[0] != '\0' || view_.candidate_count > 0; }
  bool AtLimit() const { return limitNotice_; }
  int Fd() const { return c1_ime_client_fd(&client_); }

  const struct c1_ime_response& View() const { return view_; }

  // Toggle Chinese <-> English mode (Shift+Space).
  void ToggleMode();

  // Process a raw C1-Slim key press (key-down only) while text field is focused.
  ImeAction HandleKeyDown(std::uint16_t evdevCode, bool shiftHeld);

  // Handle asynchronous readability on Fd() from the main poll loop.
  ImeAction PollReadable();

private:
  bool SendSync(const struct c1_ime_request& req, struct c1_ime_response& out, int timeoutMs = 400);
  void FailClosed();
  void ClearComposition();

  struct c1_ime_client client_;
  struct c1_ime_response view_{};
  bool focused_ = false;
  bool ready_ = false;
  bool chinese_ = false;
  bool limitNotice_ = false;
};

}  // namespace c1
