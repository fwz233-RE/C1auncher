#include "c1_device.h"

#include "Devices/Device.h"
#include "Devices/LedFrameBuffer.h"

#include <algorithm>
#include <array>
#include <atomic>
#include <mutex>
#include <string>

namespace {

std::array<Device::Display::Pixel, Device::Display::kPixelCount> g_frameBuffer{};
Device::Keyboard::MatrixKeyState g_keyboardState{};
bool g_homeButtonPressed = false;
Device::LED::detail::LedFrameBuffer g_ledFrames;
std::atomic<std::uint8_t> g_backlightLevel{Device::Display::kDefaultBacklight};
std::atomic<std::uint32_t> g_displayRev{0};
std::atomic<std::uint32_t> g_ledRev{0};

constexpr std::size_t kLogRingBytes = 64 * 1024;
std::mutex g_logMutex;
std::string g_log;
std::size_t g_logLost = 0;

constexpr bool IsValidMatrixPosition(std::size_t row, std::size_t column) {
  return row < static_cast<std::size_t>(Device::LED::kRows) &&
         column < static_cast<std::size_t>(Device::LED::kColumns);
}

constexpr std::size_t MatrixIndex(std::size_t row, std::size_t column) {
  return row * static_cast<std::size_t>(Device::LED::kColumns) + column;
}

}  // namespace

namespace c1 {

void SetMatrixKey(std::size_t row, std::size_t column, bool pressed) {
  if (!IsValidMatrixPosition(row, column)) return;
  g_keyboardState.set(MatrixIndex(row, column), pressed);
}

void ClearMatrixKeys() {
  g_keyboardState.reset();
}

void SetHomeButton(bool pressed) {
  g_homeButtonPressed = pressed;
}

std::uint32_t DisplayRevision() {
  return g_displayRev.load(std::memory_order_relaxed);
}

std::uint32_t LedRevision() {
  return g_ledRev.load(std::memory_order_relaxed);
}

}  // namespace c1

namespace Device {

namespace Display {

FrameBufferView CurrentFrameBuffer() {
  return FrameBufferView{g_frameBuffer.data(), g_frameBuffer.size(), kWidth, kHeight};
}

MutableFrameBufferView MutableFrameBuffer() {
  return MutableFrameBufferView{g_frameBuffer.data(), g_frameBuffer.size(), kWidth, kHeight};
}

void Clear(Pixel color) {
  g_frameBuffer.fill(color);
}

void Present() {
  g_displayRev.fetch_add(1, std::memory_order_relaxed);
}

void SetBacklight(std::uint8_t level) {
  g_backlightLevel.store(level, std::memory_order_relaxed);
}

std::uint8_t Backlight() {
  return g_backlightLevel.load(std::memory_order_relaxed);
}

}  // namespace Display

namespace Keyboard {

const MatrixKeyState& State() {
  return g_keyboardState;
}

}  // namespace Keyboard

namespace Buttons {

bool HomePressed() {
  return g_homeButtonPressed;
}

}  // namespace Buttons

namespace LED {

void BeginFrame() {
  g_ledFrames.BeginFrame();
}

void Present() {
  (void)g_ledFrames.Present();
  g_ledRev.fetch_add(1, std::memory_order_relaxed);
}

std::uint8_t Brightness(std::size_t row, std::size_t column) {
  if (!IsValidMatrixPosition(row, column)) return kBrightnessOff;
  return g_ledFrames.Current().levels[MatrixIndex(row, column)];
}

void SetKey(std::size_t row, std::size_t column, std::uint8_t brightness) {
  if (!IsValidMatrixPosition(row, column)) return;
  (void)g_ledFrames.SetKey(row, column, brightness);
}

void Clear() {
  (void)g_ledFrames.Fill(kBrightnessOff);
}

void Fill(std::uint8_t brightness) {
  (void)g_ledFrames.Fill(brightness);
}

void SetGlobalBrightness(std::uint8_t brightness) {
  (void)g_ledFrames.SetMaster(brightness);
}

std::uint8_t GlobalBrightness() {
  return g_ledFrames.Current().master;
}

void SetEnabled(bool enabled) {
  (void)g_ledFrames.SetEnabled(enabled);
}

bool Enabled() {
  return g_ledFrames.Current().enabled;
}

}  // namespace LED

namespace USB {

bool Connected() { return false; }
bool ReadMidi(std::uint8_t[4]) { return false; }
bool WriteMidi(const std::uint8_t[4]) { return false; }
bool ReadAppMessage(AppMessage&) { return false; }
bool WriteAppMessage(const char*, std::size_t) { return false; }

}  // namespace USB

namespace Community {

Status GetStatus() { return Status{}; }

}  // namespace Community

namespace Log {

std::size_t Take(char* destination, std::size_t capacity, std::size_t& lost) {
  std::lock_guard<std::mutex> lock(g_logMutex);
  lost = g_logLost;
  g_logLost = 0;
  const std::size_t count = std::min(capacity, g_log.size());
  std::copy_n(g_log.data(), count, destination);
  g_log.erase(0, count);
  return count;
}

std::size_t Pending() {
  std::lock_guard<std::mutex> lock(g_logMutex);
  return g_log.size();
}

void Write(std::string_view line) {
  std::lock_guard<std::mutex> lock(g_logMutex);
  g_log.append(line.data(), line.size());
  if (line.empty() || line.back() != '\n') g_log.push_back('\n');
  if (g_log.size() > kLogRingBytes) {
    g_logLost += g_log.size() - kLogRingBytes;
    g_log.erase(0, g_log.size() - kLogRingBytes);
  }
}

}  // namespace Log

namespace Background {

bool Run(void (*)()) { return false; }

}  // namespace Background

std::string Name() { return "CardenzaC1Slim"; }
std::string BackendName() { return "c1slim-linux-epd"; }

bool Init() {
  (void)Storage::Mount();
  return true;
}

void Start() {}

}  // namespace Device
