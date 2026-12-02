#include <algorithm>
#include <array>
#include <cassert>
#include <cmath>
#include <cstdio>
#include <filesystem>
#include <string>
#include <vector>

#include "Applications/Synth/GrooveApp.h"
#include "Devices/Device.h"
#include "OS/System/System.h"
#include "c1_audio.h"
#include "c1_device.h"
#include "c1_epd.h"
#include "c1_ime.h"
#include "c1_input.h"
#include "c1_labels.h"
#include "c1_music_box.h"
#include "c1_render.h"
#include "c1_samples.h"

namespace {

void TestRgb565AndDither() {
  assert(c1::Rgb565ToGray32Rank(0xFFFF) == 0);
  assert(c1::Rgb565ToGray32Rank(0x0000) == 31);
  const std::uint8_t mid = c1::Rgb565ToGray32Rank(0x7BEF);
  assert(mid >= 12 && mid <= 19);

  std::array<std::uint8_t, c1::kGray32Bytes> gray{};
  std::array<std::uint8_t, c1::kBwFrameBytes> bw{};
  gray.fill(0);
  c1::ConvertGray32ToBw(gray.data(), bw.data());
  for (std::uint8_t b : bw) assert(b == 0x00);

  gray.fill(31);
  c1::ConvertGray32ToBw(gray.data(), bw.data());
  for (std::uint8_t b : bw) assert(b == 0xFF);

  std::printf("[PASS] RGB565 & Bayer 4x4 dither\n");
}

void TestKeyMapping() {
  // Power keys must always be ignored so C1ancher core handles sleep/poweroff.
  assert(c1::IsSystemPowerKey(116));
  assert(c1::IsSystemPowerKey(143));
  assert(!c1::IsSystemPowerKey(57));

  // Global transport
  const auto play = c1::MapKeyToCardenzaMatrix(57, c1::KeyLayer::Pad, false);
  assert(play.valid && play.row == 3 && play.col == 13);

  // PAD layer: A (30) -> Pad row 3, col 1
  const auto padA = c1::MapKeyToCardenzaMatrix(30, c1::KeyLayer::Pad, false);
  assert(padA.valid && padA.row == 3 && padA.col == 1);

  // GRID layer: Q (16) -> Grid step 0 (row 0, col 9); A (30) -> Grid step 8 (row 2, col 9)
  const auto gridQ = c1::MapKeyToCardenzaMatrix(16, c1::KeyLayer::Grid, false);
  assert(gridQ.valid && gridQ.row == 0 && gridQ.col == 9);
  const auto gridA = c1::MapKeyToCardenzaMatrix(30, c1::KeyLayer::Grid, false);
  assert(gridA.valid && gridA.row == 2 && gridA.col == 9);

  // GRID layer keeps Z..M,. as live pads (row 3, col 1..8) for two-hand step entry
  const auto gridZ = c1::MapKeyToCardenzaMatrix(44, c1::KeyLayer::Grid, false);
  assert(gridZ.valid && gridZ.row == 3 && gridZ.col == 1);

  // Music Box helpers (real C1-Slim bottom row: Z..M + KEY_DELETE=111)
  assert(c1::KeyCodeToStep16(16) == 0);
  assert(c1::KeyCodeToStep16(37) == 15);
  assert(c1::KeyCodeToPitch8(44) == 0);
  assert(c1::KeyCodeToPitch8(111) == 7);
  assert(c1::KeyCodeToPitch8(52) == 7);
  const auto gridDel = c1::MapKeyToCardenzaMatrix(111, c1::KeyLayer::Grid, false);
  assert(gridDel.valid && gridDel.row == 3 && gridDel.col == 8);

  // IME keysym mapping (Shift+Q..T -> '1'..'5')
  assert(c1::KeyCodeToImeKeysym(16, true) == '1');
  assert(c1::KeyCodeToImeKeysym(20, true) == '5');
  assert(c1::KeyCodeToImeKeysym(16, false) == 'q');

  std::printf("[PASS] 40-key to 56-key mapping & IME keysyms\n");
}

void TestLabelsAndImeFallback() {
  assert(c1::LabelStore::MakeAsciiSlug("Lofi Rain 2") == "LOFI RAIN 2");
  const std::string zhSlug = c1::LabelStore::MakeAsciiSlug("夏夜八音盒");
  assert(!zhSlug.empty() && zhSlug.size() <= 16);
  for (unsigned char c : zhSlug) {
    assert((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == ' ' || c == '-');
  }

  // IME bridge cleanly degrades to English ASCII when no socket is present.
  c1::ImeBridge ime;
  assert(!ime.Focus("/tmp/nonexistent-c1-ime-test.sock", true));
  assert(ime.IsFocused() && !ime.IsConnected());
  const auto act = ime.HandleKeyDown(30, false);  // 'a'
  assert(act.consumed && act.committedUtf8 == "a");
  const auto conf = ime.HandleKeyDown(28, false);  // Enter
  assert(conf.confirmed);
  ime.Blur();
  assert(!ime.IsFocused());

  std::printf("[PASS] LabelStore UTF-8 slugs & IME fail-closed fallback\n");
}

void TestMusicBoxGuideAndAudio() {
  c1::MusicBoxGuide guide;
  guide.SetActive(true);
  guide.SetStepIndex(0, 0.0);

  std::array<std::uint8_t, c1::kGray32Bytes> gray0{};
  std::array<std::uint8_t, c1::kGray32Bytes> gray1{};
  std::array<std::uint8_t, c1::kGray32Bytes> gray2{};
  std::array<std::uint8_t, c1::kGray32Bytes> gray3{};

  assert(guide.Tick(0.05));
  guide.RenderGray32(gray0.data());

  guide.SetStepIndex(1, 0.5);
  assert(guide.TrackBoxEnabled(0));
  guide.ToggleTrackBox(0);
  assert(!guide.TrackBoxEnabled(0));
  guide.ToggleTrackBox(0);
  assert(guide.Tick(0.65));
  guide.RenderGray32(gray1.data());

  guide.SetStepIndex(2, 1.0);
  guide.ToggleFourTrackDemo();
  assert(guide.Tick(1.15));
  guide.RenderGray32(gray2.data());

  guide.SetStepIndex(3, 1.5);
  const std::size_t beforePins = guide.Pins().size();
  guide.TogglePinAt(1, 3, true);
  assert(guide.Pins().size() == beforePins + 1);
  assert(guide.Tick(1.65));
  guide.RenderGray32(gray3.data());

  assert(gray0 != gray1);
  assert(gray1 != gray2);
  assert(gray2 != gray3);

  // Verify guide audio voices render non-zero stereo PCM
  c1::SetSynthMixMuted(true);
  std::vector<std::int16_t> pcm(2048 * 2, 0);
  c1::RenderMixedAudio44k(pcm.data(), 2048);
  int peak = 0;
  for (std::int16_t s : pcm) peak = std::max(peak, std::abs(static_cast<int>(s)));
  assert(peak > 200);

  // Preset cycling, pause/resume, and clear
  assert(guide.PresetIndex() == 0);
  guide.CyclePreset();
  assert(guide.PresetIndex() == 1);
  assert(std::string(guide.PresetName()) == "卡农");
  guide.TogglePaused(2.5);
  assert(guide.Paused());
  assert(!guide.Tick(3.0));  // paused guide does not advance
  guide.TogglePaused(3.0);
  assert(!guide.Paused());
  guide.ClearPins();
  assert(guide.Pins().empty());
  guide.LoadPreset(2);
  assert(!guide.Pins().empty());

  std::printf("[PASS] Music Box 4-step visual, presets, pause & bell/ensemble audio (peak=%d)\n", peak);
}

void TestFullCardenzaSynthBootAndRender() {
  const std::string tmpDir = "/tmp/cardenza-c1slim-test-data";
  std::error_code ec;
  std::filesystem::remove_all(tmpDir, ec);
  c1::SetStorageRoot(tmpDir);

  c1::AudioConfig ac;
  ac.enableOutput = false;
  c1::ConfigureAudio(ac);

  assert(os::system::Begin());
  auto* app = dynamic_cast<apps::GrooveApp*>(os::system::ActiveApplication());
  assert(app != nullptr);
  os::system::RunFrame(true);
  assert(c1::DisplayRevision() >= 1);

  // Start playback and verify real AMY + CardenzaSynth core renders audible stereo audio!
  c1::SetSynthMixMuted(false);
  c1::SetMatrixKey(3, 13, true);
  os::system::RunFrame(false);
  c1::SetMatrixKey(3, 13, false);

  std::vector<std::int16_t> pcm(4096 * 2, 0);
  int peak = 0;
  for (int i = 0; i < 8; ++i) {
    os::system::RunFrame(false);
    c1::RenderMixedAudio44k(pcm.data(), 4096);
    for (std::int16_t s : pcm) peak = std::max(peak, std::abs(static_cast<int>(s)));
  }
  assert(peak > 100);

  // Compose 296x152 output & verify PNG writer
  std::array<std::uint8_t, c1::kGray32Bytes> out{};
  c1::HudState hud;
  hud.layer = c1::KeyLayer::Grid;
  hud.projectTitleUtf8 = "测试工程";
  c1::ComposeGrooveFrame(out.data(), Device::Display::CurrentFrameBuffer(), hud);
  const std::string pngPath = tmpDir + "/test-groove.png";
  assert(c1::WriteGray32Png(pngPath, out.data()));
  assert(std::filesystem::file_size(pngPath, ec) > 10000);

  // Verify starter Sampler WAV pack seeding (4 instruments) & idempotency
  const std::string sampleDir = tmpDir + "/Samples";
  assert(c1::EnsureStarterSamples(sampleDir) == 4);
  assert(c1::EnsureStarterSamples(sampleDir) == 0);
  assert(std::filesystem::file_size(sampleDir + "/MUSICBOX.WAV", ec) > 80000);
  assert(std::filesystem::file_size(sampleDir + "/KALIMBA.WAV", ec) > 80000);
  assert(std::filesystem::file_size(sampleDir + "/ELECTRIC-EP.WAV", ec) > 80000);
  assert(std::filesystem::file_size(sampleDir + "/WARM-BASS.WAV", ec) > 60000);

  // Verify export WAV path generator
  const std::string expDir = c1::ResolveExportDirectory(tmpDir);
  const std::string wavOut = c1::MakeExportWavPath(expDir, "cardenza");
  assert(wavOut.find("cardenza-") != std::string::npos && wavOut.size() > 16);

  // Verify full-duplex ES8326 input rate tracks output rate (48 kHz)
  const auto inInfo = Device::Audio::InputInfo();
  assert(inInfo.sampleRate == 48000);
  assert(inInfo.channelCount == 1);
  assert(inInfo.bitsPerSample == 16);

  os::system::Shutdown();
  std::filesystem::remove_all(tmpDir, ec);
  std::printf("[PASS] Full CardenzaSynth GrooveApp boot, audio mix (peak=%d) & 296x152 composite\n", peak);
}

}  // namespace

int main() {
  TestRgb565AndDither();
  TestKeyMapping();
  TestLabelsAndImeFallback();
  TestMusicBoxGuideAndAudio();
  TestFullCardenzaSynthBootAndRender();
  std::printf("ALL C1-SLIM CARDENZA TESTS PASSED.\n");
  return 0;
}
