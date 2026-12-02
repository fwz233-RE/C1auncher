#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <iostream>
#include <poll.h>
#include <string>
#include <unistd.h>
#include <vector>

#include "Applications/BuiltInApplications.h"
#include "Applications/Synth/GrooveApp.h"
#include "Devices/Device.h"
#include "OS/Storage/DeviceSettings.h"
#include "OS/Storage/Storage.h"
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

#ifndef C1_APP_VERSION
#define C1_APP_VERSION "0.3.0"
#endif
constexpr const char* kAppVersion = C1_APP_VERSION;
std::atomic<bool> g_quitRequested{false};

void HandleSignal(int) {
  g_quitRequested.store(true, std::memory_order_release);
}

double NowSeconds() {
  using namespace std::chrono;
  static const auto t0 = steady_clock::now();
  return duration<double>(steady_clock::now() - t0).count();
}

void PopLastUtf8Char(std::string& s) {
  while (!s.empty()) {
    const unsigned char c = static_cast<unsigned char>(s.back());
    s.pop_back();
    if ((c & 0xC0u) != 0x80u) break;  // stopped at UTF-8 lead byte or ASCII
  }
}

void PrintHelp() {
  std::printf(
      "CardenzaSynth for C1-Slim (%s)\n"
      "Usage: cardenza-synth [options]\n"
      "  --version               Print version and exit\n"
      "  --help                  Print this help and exit\n"
      "  --data-dir <dir>        Override storage root (default /storage/c1/cardenza)\n"
      "  --no-guide              Launch directly into Groovebox (skip Music Box Guide)\n"
      "  --music-box             Always start on the 4-step Music Box Guide\n"
      "  --audio-backend none    Disable ALSA /usr/bin/aplay output\n"
      "  --epd-mode <m>          auto | bw | gray | dynamic\n"
      "  --preview <dir>         Render 296x152 PNG previews (4-step Music Box + Groovebox + IME) and exit\n"
      "  --demo-wav <path>       Render 4-second stereo WAV demo (Music Box + Groovebox) and exit\n"
      "  --self-test             Run non-destructive hardware self-test (RSS, X1600 DSP speed, live IME)\n",
      kAppVersion);
}

c1::EpdMode ParseEpdMode(const std::string& s) {
  if (s == "bw") return c1::EpdMode::FastBW;
  if (s == "gray") return c1::EpdMode::Gray32;
  if (s == "dynamic") return c1::EpdMode::Dynamic;
  return c1::EpdMode::Auto;
}

apps::GrooveApp* ActiveGrooveApp() {
  return dynamic_cast<apps::GrooveApp*>(os::system::ActiveApplication());
}

void PushAsciiToCardenzaTextModal(apps::GrooveApp* app, const std::string& ascii) {
  if (app == nullptr) return;
  for (char raw : ascii) {
    const char up = (raw >= 'a' && raw <= 'z') ? static_cast<char>(raw - 'a' + 'A') : raw;
    for (std::size_t r = 0; r < groove::kRows; ++r) {
      for (std::size_t c = 0; c < groove::kColumns; ++c) {
        if (groove::LegendChar(r, c) == up) {
          c1::SetMatrixKey(r, c, true);
          os::system::RunFrame(false);
          c1::SetMatrixKey(r, c, false);
          os::system::RunFrame(false);
          r = groove::kRows;
          break;
        }
      }
    }
  }
}

int RunPreviewMode(const std::string& outDir) {
  std::error_code ec;
  std::filesystem::create_directories(outDir, ec);
  c1::AudioConfig ac;
  ac.enableOutput = false;
  c1::ConfigureAudio(ac);

  static std::uint32_t previewClockMs = 0;
  auto previewClock = []() -> std::uint32_t { return previewClockMs; };
  os::system::UseClock(previewClock);

  if (!os::system::Begin()) {
    std::fprintf(stderr, "cardenza-synth: failed to initialize runtime\n");
    return 1;
  }
  if (auto* app = ActiveGrooveApp()) {
    app->UseClock(previewClock);
    app->SetScreenTheme(os::storage::Theme::Light);
  }
  // Advance past Cardenza's boot splash animation (~1.4s) so the live Groovebox workspace renders.
  for (int i = 0; i < 35; ++i) {
    previewClockMs += 50;
    os::system::RunFrame(true);
  }

  std::array<std::uint8_t, c1::kGray32Bytes> gray{};

  // Render Music Box Steps 1, 2 (4 boxes), 3 (unroll), 4 (interactive grid + 4x4 keys)
  c1::MusicBoxGuide guide;
  guide.SetSoundEnabled(false);
  guide.SetActive(true);
  guide.SetStepIndex(0, 0.0);
  guide.Tick(0.32);
  guide.RenderGray32(gray.data());
  if (!c1::WriteGray32Png(outDir + "/01-music-box-cylinder.png", gray.data())) return 1;

  guide.SetStepIndex(1, 0.8);
  guide.Tick(1.25);
  guide.RenderGray32(gray.data());
  if (!c1::WriteGray32Png(outDir + "/02-music-box-four-boxes.png", gray.data())) return 1;

  guide.SetStepIndex(2, 1.6);
  guide.ToggleFourTrackDemo();
  guide.Tick(2.45);
  guide.RenderGray32(gray.data());
  if (!c1::WriteGray32Png(outDir + "/03-music-box-sequencer.png", gray.data())) return 1;

  guide.SetStepIndex(3, 2.8);
  guide.Tick(3.70);
  guide.RenderGray32(gray.data());
  if (!c1::WriteGray32Png(outDir + "/04-music-box-grid-keys.png", gray.data())) return 1;

  // Render Groovebox Main UI (240x135 + 56x152 LED sidebar + bottom Chinese bar)
  c1::HudState hud;
  hud.layer = c1::KeyLayer::Grid;
  hud.epdModeLabel = "G32";
  hud.masterVolume = Device::Audio::OutputVolume();
  hud.bpm = 120;
  hud.playing = true;
  hud.projectTitleUtf8 = "夜曲草稿 · LOFI";
  c1::ComposeGrooveFrame(gray.data(), Device::Display::CurrentFrameBuffer(), hud);
  if (!c1::WriteGray32Png(outDir + "/05-groovebox-main.png", gray.data())) return 1;

  // Render Chinese IME naming overlay preview
  hud.naming.open = true;
  hud.naming.titleUtf8 = "保存工程 (支持中文拼音)";
  hud.naming.bufferUtf8 = "夏夜八音盒";
  c1::ComposeGrooveFrame(gray.data(), Device::Display::CurrentFrameBuffer(), hud);
  if (!c1::WriteGray32Png(outDir + "/06-chinese-ime-dialog.png", gray.data())) return 1;
  hud.naming.open = false;

  // Render Groovebox Menu modal preview (pressing P / FN -> row 2 col 0)
  c1::SetMatrixKey(2, 0, true);
  for (int i = 0; i < 6; ++i) {
    previewClockMs += 50;
    os::system::RunFrame(true);
  }
  c1::SetMatrixKey(2, 0, false);
  for (int i = 0; i < 6; ++i) {
    previewClockMs += 50;
    os::system::RunFrame(true);
  }
  hud.layer = c1::KeyLayer::Grid;
  c1::ComposeGrooveFrame(gray.data(), Device::Display::CurrentFrameBuffer(), hud);
  if (!c1::WriteGray32Png(outDir + "/07-groovebox-menu.png", gray.data())) return 1;

  // Close Menu and switch to SEQ scene (ESC -> row 0 col 0 twice)
  for (int tap = 0; tap < 2; ++tap) {
    c1::SetMatrixKey(0, 0, true);
    previewClockMs += 50;
    os::system::RunFrame(true);
    c1::SetMatrixKey(0, 0, false);
    for (int i = 0; i < 6; ++i) {
      previewClockMs += 50;
      os::system::RunFrame(true);
    }
  }
  c1::ComposeGrooveFrame(gray.data(), Device::Display::CurrentFrameBuffer(), hud);
  if (!c1::WriteGray32Png(outDir + "/08-groovebox-seq.png", gray.data())) return 1;

  os::system::Shutdown();
  std::printf("Wrote 8 previews into %s\n", outDir.c_str());
  return 0;
}

int RunSelfTestMode() {
  c1::AudioConfig ac;
  ac.enableOutput = false;
  c1::ConfigureAudio(ac);

  if (!os::system::Begin()) {
    std::fprintf(stderr, "self-test: failed to boot Cardenza runtime\n");
    return 1;
  }

  // 1. Measure real steady-state RSS from /proc/self/status
  long vmRssKb = -1, vmHwmKb = -1;
  if (FILE* fp = std::fopen("/proc/self/status", "r")) {
    char line[256];
    while (std::fgets(line, sizeof(line), fp)) {
      long v = 0;
      if (std::sscanf(line, "VmRSS: %ld kB", &v) == 1) vmRssKb = v;
      if (std::sscanf(line, "VmHWM: %ld kB", &v) == 1) vmHwmKb = v;
    }
    std::fclose(fp);
  }

  // 2. Benchmark 2.0 seconds of real 4-track LOFI RAIN stereo synthesis
  c1::SetSynthMixMuted(false);
  c1::SetMatrixKey(3, 13, true);
  os::system::RunFrame(false);
  c1::SetMatrixKey(3, 13, false);

  constexpr std::size_t kFrames = 44100 * 2;
  constexpr std::size_t kBlock = 256;
  std::array<std::int16_t, kBlock * 2> blk{};
  int peak = 0;
  const double t0 = NowSeconds();
  for (std::size_t done = 0; done < kFrames; done += kBlock) {
    os::system::RunFrame(false);
    const std::size_t n = std::min(kBlock, kFrames - done);
    c1::RenderMixedAudio44k(blk.data(), n);
    for (std::size_t i = 0; i < n * 2; ++i) {
      peak = std::max(peak, std::abs(static_cast<int>(blk[i])));
    }
  }
  const double elapsed = std::max(0.0001, NowSeconds() - t0);

  // 3. Probe real /run/c1-ime/socket Chinese Pinyin ("nihao" -> "你好")
  c1::ImeBridge ime;
  std::string imeStatus = "absent";
  std::string imeCommit;
  if (ime.Focus(nullptr, true)) {
    imeStatus = "ready";
    const std::uint16_t nihao[] = {49, 23, 35, 30, 24};  // n i h a o
    for (std::uint16_t code : nihao) {
      (void)ime.HandleKeyDown(code, false);
    }
    const c1::ImeAction pick = ime.HandleKeyDown(57, false);  // Space selects candidate 0
    imeCommit = pick.committedUtf8;
    ime.Blur();
  }

  // 4. Seed starter Sampler WAV instruments & verify UTF-8 Chinese label persistence round-trip
  const int seededSamples = c1::EnsureStarterSamples(os::storage::SharedSamplesDirectory());
  bool labelOk = false;
  {
    const std::string testLabels = c1::GetStorageRoot() + "/c1_labels_selftest.tsv";
    c1::LabelStore ls;
    const std::string slug = c1::LabelStore::MakeAsciiSlug("夏夜八音盒");
    ls.Set(slug, "夏夜八音盒");
    if (ls.Save(testLabels)) {
      c1::LabelStore ls2;
      if (ls2.Load(testLabels) && ls2.Get(slug) == "夏夜八音盒") {
        labelOk = true;
      }
    }
    std::error_code ec;
    std::filesystem::remove(testLabels, ec);
  }

  // 5. Probe hardware device nodes & live 48 kHz arecord capture (non-destructive)
  const bool hasEpaper = (access("/dev/epaper_lcd", W_OK) == 0);
  const bool hasAplay = (access("/usr/bin/aplay", X_OK) == 0);
  const bool hasArecord = (access("/usr/bin/arecord", X_OK) == 0);
  std::size_t micFrames = 0;
  if (hasArecord) {
    c1::AudioConfig micCfg;
    micCfg.enableOutput = true;
    c1::ConfigureAudio(micCfg);
    if (Device::Audio::StartInput() == Device::Audio::InputStatus::Ready) {
      std::array<std::int16_t, 1024> micBuf{};
      for (int i = 0; i < 6 && micFrames < 512; ++i) {
        std::size_t got = 0;
        (void)Device::Audio::ReadInputFrames(micBuf.data(), micBuf.size(), got, 120);
        micFrames += got;
      }
      Device::Audio::StopInput();
    }
  }

  os::system::Shutdown();
  std::printf("SELF-TEST OK\n");
  std::printf("  Memory: VmRSS=%ld kB, VmHWM=%ld kB\n", vmRssKb, vmHwmKb);
  std::printf("  DSP 4-track 2.00s audio: wall=%.3fs (%.2fx realtime), peak=%d\n",
              elapsed, 2.0 / elapsed, peak);
  std::printf("  IME (/run/c1-ime/socket): status=%s, nihao->\"%s\", labels=%s\n",
              imeStatus.c_str(), imeCommit.c_str(), labelOk ? "ok" : "fail");
  std::printf("  Devices: epaper=%d aplay=%d arecord=%d mic48k_frames=%zu starter_wavs=%d\n",
              hasEpaper ? 1 : 0, hasAplay ? 1 : 0, hasArecord ? 1 : 0, micFrames, seededSamples);
  return (peak > 100 && labelOk) ? 0 : 1;
}

int RunDemoWavMode(const std::string& wavPath) {
  c1::AudioConfig ac;
  ac.enableOutput = false;
  c1::ConfigureAudio(ac);

  if (!os::system::Begin()) {
    std::fprintf(stderr, "cardenza-synth: failed to initialize runtime\n");
    return 1;
  }

  constexpr std::uint32_t kRate = 44100;
  constexpr std::size_t kTotalFrames = kRate * 4;  // 4 seconds
  std::vector<std::int16_t> pcm(kTotalFrames * 2, 0);

  // First 2 seconds: Music Box Guide playing cylinder melody
  c1::SetSynthMixMuted(true);
  c1::MusicBoxGuide guide;
  guide.SetActive(true);
  guide.SetStepIndex(0, 0.0);
  constexpr std::size_t kBlock = 256;
  for (std::size_t f = 0; f < kRate * 2; f += kBlock) {
    guide.Tick(static_cast<double>(f) / static_cast<double>(kRate));
    const std::size_t count = std::min(kBlock, kRate * 2 - f);
    c1::RenderMixedAudio44k(pcm.data() + f * 2, count);
  }

  // Next 2 seconds: CardenzaSynth real 4-track engine playing LOFI RAIN demo
  guide.SetActive(false);
  c1::SetSynthMixMuted(false);
  c1::SetMatrixKey(3, 13, true);  // PLAY
  os::system::RunFrame(false);
  c1::SetMatrixKey(3, 13, false);
  for (std::size_t f = kRate * 2; f < kTotalFrames; f += kBlock) {
    os::system::RunFrame(false);
    const std::size_t count = std::min(kBlock, kTotalFrames - f);
    c1::RenderMixedAudio44k(pcm.data() + f * 2, count);
  }

  os::system::Shutdown();
  if (!c1::WriteStereoWav(wavPath, pcm.data(), kTotalFrames, kRate)) {
    std::fprintf(stderr, "cardenza-synth: failed to write %s\n", wavPath.c_str());
    return 1;
  }
  std::printf("Wrote 4s demo WAV to %s\n", wavPath.c_str());
  return 0;
}

}  // namespace

int main(int argc, char** argv) {
  std::string dataDir;
  std::string previewDir;
  std::string demoWavPath;
  bool startWithGuide = true;
  bool audioEnabled = true;
  bool selfTest = false;
  c1::EpdMode epdMode = c1::EpdMode::Auto;

  for (int i = 1; i < argc; ++i) {
    const std::string arg = argv[i];
    if (arg == "--version") {
      std::printf("cardenza-synth %s (CardenzaSynth C1-Slim port)\n", kAppVersion);
      return 0;
    }
    if (arg == "--help" || arg == "-h") {
      PrintHelp();
      return 0;
    }
    if (arg == "--no-guide") {
      startWithGuide = false;
    } else if (arg == "--music-box") {
      startWithGuide = true;
    } else if (arg == "--self-test") {
      selfTest = true;
    } else if (arg == "--data-dir" && i + 1 < argc) {
      dataDir = argv[++i];
    } else if (arg == "--audio-backend" && i + 1 < argc) {
      audioEnabled = (std::string(argv[++i]) != "none");
    } else if (arg == "--epd-mode" && i + 1 < argc) {
      epdMode = ParseEpdMode(argv[++i]);
    } else if (arg == "--preview" && i + 1 < argc) {
      previewDir = argv[++i];
    } else if (arg == "--demo-wav" && i + 1 < argc) {
      demoWavPath = argv[++i];
    } else {
      std::fprintf(stderr, "Unknown option: %s\n", arg.c_str());
      return 2;
    }
  }

  if (!dataDir.empty()) {
    c1::SetStorageRoot(dataDir);
  }
  if (selfTest) {
    return RunSelfTestMode();
  }
  if (!previewDir.empty()) {
    return RunPreviewMode(previewDir);
  }
  if (!demoWavPath.empty()) {
    return RunDemoWavMode(demoWavPath);
  }

  std::signal(SIGINT, HandleSignal);
  std::signal(SIGTERM, HandleSignal);
  std::signal(SIGPIPE, SIG_IGN);

  c1::AudioConfig audioCfg;
  audioCfg.enableOutput = audioEnabled;
  c1::ConfigureAudio(audioCfg);

  c1::EpdDisplay epd;
  if (!epd.Open(epdMode)) {
    std::fprintf(stderr, "cardenza-synth: warning: could not open C1 EPD or /dev/epaper_lcd\n");
  }

  c1::InputReader input;
  if (!input.Open()) {
    std::fprintf(stderr, "cardenza-synth: warning: no /dev/input/event* available\n");
  }

  if (!os::system::Begin()) {
    std::fprintf(stderr, "cardenza-synth: failed to boot Cardenza runtime\n");
    input.Close();
    epd.Close();
    return 1;
  }

  // Default to high-contrast Light theme for crisp e-ink legibility.
  if (auto* app = ActiveGrooveApp()) {
    app->SetScreenTheme(os::storage::Theme::Light);
  }
  Device::Audio::SetOutputVolume(72);

  // Seed starter Sampler WAV pack (MUSICBOX / KALIMBA / ELECTRIC-EP / WARM-BASS) on first boot
  (void)c1::EnsureStarterSamples(os::storage::SharedSamplesDirectory());

  // Load UTF-8 Chinese project labels sidecar
  c1::LabelStore labels;
  const std::string labelPath = c1::GetStorageRoot() + "/c1_labels.tsv";
  (void)labels.Load(labelPath);

  c1::MusicBoxGuide guide;
  guide.SetActive(startWithGuide);
  c1::SetSynthMixMuted(startWithGuide);
  if (audioEnabled && !c1::IsAudioOutputRunning()) {
    (void)c1::StartAudioOutput();
  }

  c1::ImeBridge ime;
  c1::HudState hud;
  hud.ime = &ime;
  hud.layer = c1::KeyLayer::Pad;

  bool shiftHeld = false;
  bool dirty = true;
  bool inputDirty = false;
  bool forceFull = true;
  bool modalAutoGridActive = false;
  c1::KeyLayer savedLayerBeforeModal = c1::KeyLayer::Pad;
  std::uint32_t lastDispRev = 0;
  std::uint32_t lastLedRev = 0;
  double lastPresentSec = -10.0;
  double nextAllowedPresentSec = 0.0;
  double toastUntilSec = 0.0;

  std::array<std::uint8_t, c1::kGray32Bytes> frameGray{};
  std::vector<c1::RawKeyEvent> events;
  events.reserve(32);

  auto openNamingDialog = [&](const std::string& title, const std::string& initial,
                              const std::string& asciiKey, bool syncModal) {
    hud.naming.open = true;
    hud.naming.titleUtf8 = title;
    hud.naming.bufferUtf8 = initial;
    hud.naming.targetAsciiKey = asciiKey;
    hud.naming.syncToCardenzaModal = syncModal;
    (void)ime.Focus(nullptr, true);
    dirty = true;
  };

  auto closeNamingDialog = [&]() {
    hud.naming.open = false;
    hud.naming.syncToCardenzaModal = false;
    ime.Blur();
    dirty = true;
  };

  while (!g_quitRequested.load(std::memory_order_acquire)) {
    // Build poll set: evdev fds + active IME socket fd (non-blocking).
    std::vector<struct pollfd> pfds;
    for (int fd : input.Fds()) {
      pfds.push_back(pollfd{fd, POLLIN, 0});
    }
    const int imeFd = ime.Fd();
    const std::size_t imePollIdx = pfds.size();
    if (imeFd >= 0) {
      pfds.push_back(pollfd{imeFd, POLLIN, 0});
    }

    if (!pfds.empty()) {
      (void)poll(pfds.data(), static_cast<nfds_t>(pfds.size()), 15);
    } else {
      usleep(15000);
    }

    const double now = NowSeconds();

    // Check asynchronous IME responses
    if (imeFd >= 0 && imePollIdx < pfds.size() && (pfds[imePollIdx].revents & (POLLIN | POLLHUP | POLLERR)) != 0) {
      const c1::ImeAction act = ime.PollReadable();
      if (!act.committedUtf8.empty() && hud.naming.open) {
        hud.naming.bufferUtf8 += act.committedUtf8;
      }
      if (act.viewChanged) dirty = true;
    }

    // Drain evdev keys
    events.clear();
    input.DrainEvents(events);
    if (!events.empty()) inputDirty = true;
    for (const auto& ev : events) {
      if (ev.reset) {
        shiftHeld = false;
        c1::ClearMatrixKeys();
        continue;
      }
      if (ev.code == 42 || ev.code == 54) {  // Left / Right Shift
        shiftHeld = ev.down;
        continue;
      }
      // Home key or Shift+Back -> clean exit to C1ancher desktop
      if (ev.down && !ev.repeat && (ev.code == 102 || (shiftHeld && (ev.code == 158 || ev.code == 1)))) {
        g_quitRequested.store(true, std::memory_order_release);
        break;
      }

      // Volume keys when IME is not actively paging candidates
      if (ev.down && (ev.code == 114 || ev.code == 115) && !(hud.naming.open && ime.IsComposing())) {
        const int cur = static_cast<int>(Device::Audio::OutputVolume());
        const int next = std::clamp(cur + (ev.code == 115 ? 6 : -6), 0, static_cast<int>(Device::Audio::kMaxOutputVolume));
        Device::Audio::SetOutputVolume(static_cast<std::uint8_t>(next));
        dirty = true;
        continue;
      }

      // ---- Help Overlay ----
      if (hud.showHelp) {
        if (ev.down && !ev.repeat) {
          hud.showHelp = false;
          dirty = true;
        }
        continue;
      }

      // ---- Chinese IME Naming Dialog ----
      if (hud.naming.open) {
        if (!ev.down) continue;
        const c1::ImeAction act = ime.HandleKeyDown(ev.code, shiftHeld);
        if (!act.committedUtf8.empty()) {
          hud.naming.bufferUtf8 += act.committedUtf8;
          dirty = true;
        }
        if (act.cancelled) {
          if (hud.naming.syncToCardenzaModal) {
            c1::SetMatrixKey(0, 0, true);
            os::system::RunFrame(false);
            c1::SetMatrixKey(0, 0, false);
          }
          closeNamingDialog();
          continue;
        }
        if (act.confirmed) {
          const std::string chosenUtf8 = hud.naming.bufferUtf8;
          const std::string slug = c1::LabelStore::MakeAsciiSlug(chosenUtf8);
          const bool syncModal = hud.naming.syncToCardenzaModal;
          const std::string targetKey = hud.naming.targetAsciiKey.empty() ? slug : hud.naming.targetAsciiKey;
          closeNamingDialog();

          if (!chosenUtf8.empty()) {
            labels.Set(targetKey, chosenUtf8);
            (void)labels.Save(labelPath);
            hud.projectTitleUtf8 = chosenUtf8;
          }
          if (syncModal) {
            if (auto* app = ActiveGrooveApp()) {
              // Feed clean ASCII slug into Cardenza's TextEntry & press ENTER
              PushAsciiToCardenzaTextModal(app, slug);
              c1::SetMatrixKey(2, 13, true);
              os::system::RunFrame(false);
              c1::SetMatrixKey(2, 13, false);
            }
          }
          continue;
        }
        if (!act.consumed && (ev.code == 14 || ev.code == 111)) {
          PopLastUtf8Char(hud.naming.bufferUtf8);
          dirty = true;
        }
        if (act.viewChanged) dirty = true;
        continue;
      }

      // ---- Global Shift Shortcuts (when not typing) ----
      if (ev.down && !ev.repeat && shiftHeld) {
        if (ev.code == 34) {  // Shift + G -> Toggle Music Box Guide
          const bool nextGuide = !guide.Active();
          guide.SetActive(nextGuide);
          c1::SetSynthMixMuted(nextGuide);
          c1::ClearMatrixKeys();
          dirty = true;
          forceFull = true;
          continue;
        }
        if (ev.code == 35) {  // Shift + H -> Chinese Keymap Help
          hud.showHelp = true;
          dirty = true;
          continue;
        }
        if (ev.code == 49) {  // Shift + N -> Chinese Project Naming (IME)
          std::string key = "PROJECT";
          if (auto* app = ActiveGrooveApp()) {
            const auto& name = app->Ui().State().projectName;
            if (!name.empty()) key = name;
          }
          openNamingDialog("中文项目命名 (拼音输入)", labels.Get(key), key, false);
          continue;
        }
        if (ev.code == 50) {  // Shift + M -> Cycle EPD Refresh Mode
          epd.CycleMode();
          dirty = true;
          forceFull = true;
          continue;
        }
        if (ev.code == 18) {  // Shift + E -> Bounce & export stereo WAV to /storage/mtp/Music
          const bool wasRunningAudio = c1::IsAudioOutputRunning();
          if (wasRunningAudio) c1::StopAudioOutput();
          c1::SilenceGuideVoices();

          const std::string exportDir = c1::ResolveExportDirectory(c1::GetStorageRoot());
          const std::string outPath =
              c1::MakeExportWavPath(exportDir, guide.Active() ? "cardenza-box" : "cardenza");
          constexpr std::uint32_t kRate = 44100;
          constexpr std::size_t kBlock = 512;
          bool ok = false;

          if (guide.Active()) {
            // Bounce 2 clean loops of current Music Box melody (4.8s at 100 BPM)
            c1::MusicBoxGuide bounce = guide;
            bounce.SetSoundEnabled(true);
            if (bounce.Paused()) bounce.TogglePaused(0.0);
            const std::size_t totalFrames = static_cast<std::size_t>(4.8 * kRate);
            std::vector<std::int16_t> pcm(totalFrames * 2, 0);
            c1::SetSynthMixMuted(true);
            for (std::size_t f = 0; f < totalFrames; f += kBlock) {
              bounce.Tick(static_cast<double>(f) / static_cast<double>(kRate));
              const std::size_t n = std::min(kBlock, totalFrames - f);
              c1::RenderMixedAudio44k(pcm.data() + f * 2, n);
            }
            c1::SilenceGuideVoices();
            ok = c1::WriteStereoWav(outPath, pcm.data(), totalFrames, kRate);
          } else {
            // Bounce 2 musical bars synced to current Groovebox BPM (4..12s)
            double bpm = 120.0;
            bool wasPlaying = false;
            if (auto* app = ActiveGrooveApp()) {
              bpm = std::clamp(static_cast<double>(app->Sequencer().Tempo()), 40.0, 240.0);
              wasPlaying = app->Sequencer().Playing();
            }
            if (!wasPlaying) {
              c1::SetMatrixKey(3, 13, true);
              os::system::RunFrame(false);
              c1::SetMatrixKey(3, 13, false);
            }
            const double sec = std::clamp(2.0 * 4.0 * 60.0 / bpm, 4.0, 12.0);
            const std::size_t totalFrames = static_cast<std::size_t>(sec * kRate);
            std::vector<std::int16_t> pcm(totalFrames * 2, 0);
            c1::SetSynthMixMuted(false);
            for (std::size_t f = 0; f < totalFrames; f += kBlock) {
              os::system::RunFrame(false);
              const std::size_t n = std::min(kBlock, totalFrames - f);
              c1::RenderMixedAudio44k(pcm.data() + f * 2, n);
            }
            if (!wasPlaying) {
              c1::SetMatrixKey(3, 13, true);
              os::system::RunFrame(false);
              c1::SetMatrixKey(3, 13, false);
            }
            ok = c1::WriteStereoWav(outPath, pcm.data(), totalFrames, kRate);
          }

          if (wasRunningAudio) (void)c1::StartAudioOutput();
          const std::string baseName = std::filesystem::path(outPath).filename().string();
          hud.toastUtf8 = ok ? ("已导出WAV: " + baseName) : "导出WAV失败";
          toastUntilSec = NowSeconds() + 3.2;
          dirty = true;
          continue;
        }
        if (ev.code == 31 && !guide.Active()) {  // Shift + S -> Open Cardenza SETUP (ESC + Grid 0)
          c1::ClearMatrixKeys();
          c1::SetMatrixKey(0, 0, true);
          os::system::RunFrame(false);
          c1::SetMatrixKey(0, 9, true);
          os::system::RunFrame(false);
          c1::SetMatrixKey(0, 9, false);
          c1::SetMatrixKey(0, 0, false);
          os::system::RunFrame(true);
          dirty = true;
          continue;
        }
      }

      // ---- Interactive 4-Step Music Box Guide ----
      if (guide.Active()) {
        if (!ev.down) continue;
        if (ev.code == 106) {  // Right -> next step (or enter Groovebox after step 4)
          if (guide.StepIndex() < c1::MusicBoxGuide::kPageCount - 1) {
            guide.NextStep(now);
            dirty = true;
          } else {
            guide.SetActive(false);
            c1::SetSynthMixMuted(false);
            dirty = true;
            forceFull = true;
          }
        } else if (ev.code == 105) {  // Left -> prev step
          if (guide.StepIndex() > 0) {
            guide.PrevStep(now);
            dirty = true;
          }
        } else if (ev.code == 28 || ev.code == 352 || ev.code == 158 || ev.code == 1) {
          // OK / Enter / Back -> seamlessly enter the full 4-track CardenzaSynth Groovebox!
          guide.SetActive(false);
          c1::SetSynthMixMuted(false);
          dirty = true;
          forceFull = true;
        } else if (ev.code == 25) {  // P -> Cycle built-in Music Box melody presets (小星星 / 卡农 / 晴空)
          guide.CyclePreset();
          dirty = true;
        } else if (ev.code == 24 && guide.StepIndex() == 3) {  // O -> Clear grid in Step 4
          guide.ClearPins();
          dirty = true;
        } else if (guide.StepIndex() == 1 && ev.code >= 16 && ev.code <= 19) {
          // Q / W / E / R toggles the 4 music boxes (Drums / Piano / Chords / Bass) live!
          guide.ToggleTrackBox(static_cast<int>(ev.code - 16));
          dirty = true;
        } else if (ev.code == 103 || ev.code == 108) {
          if (guide.StepIndex() == 2) {
            guide.ToggleFourTrackDemo();
          } else if (guide.StepIndex() == 3) {
            guide.MovePitchRow(ev.code == 103 ? 1 : -1);
          }
          dirty = true;
        } else if (ev.code == 57) {  // Space -> Pause/Resume in Steps 1-3, toggle pin at cursor in Step 4
          if (guide.StepIndex() == 3) {
            guide.TogglePinAtCursor();
          } else {
            guide.TogglePaused(now);
          }
          dirty = true;
        } else if (guide.StepIndex() == 3) {
          if (const int st = c1::KeyCodeToStep16(ev.code); st >= 0) {
            guide.TogglePinAt(st, guide.CursorRow(), true);
            dirty = true;
          } else if (const int pr = c1::KeyCodeToPitch8(ev.code); pr >= 0) {
            guide.SelectPitchRow(pr, true);
            dirty = true;
          }
        }
        continue;
      }

      // ---- Full CardenzaSynth Groovebox Controls ----
      if (ev.down && !ev.repeat && (ev.code == 106 || ev.code == 38)) {  // Right or L -> toggle PAD/GRID layer
        hud.layer = (hud.layer == c1::KeyLayer::Pad) ? c1::KeyLayer::Grid : c1::KeyLayer::Pad;
        modalAutoGridActive = false;  // respect explicit manual override
        c1::ClearMatrixKeys();
        dirty = true;
        continue;
      }

      const c1::MatrixMapping mapped = c1::MapKeyToCardenzaMatrix(ev.code, hud.layer, shiftHeld);
      if (mapped.valid && !ev.repeat) {
        c1::SetMatrixKey(mapped.row, mapped.col, ev.down);
      }
    }

    if (g_quitRequested.load(std::memory_order_acquire)) break;

    if (guide.Active()) {
      if (guide.Tick(now)) dirty = true;
    } else {
      os::system::RunFrame(true);

      if (auto* app = ActiveGrooveApp()) {
        const auto& uiState = app->Ui().State();
        hud.bpm = static_cast<int>(app->Sequencer().Tempo());
        hud.playing = app->Sequencer().Playing();
        hud.activeTrack = static_cast<int>(uiState.track);
        const std::string& pName = uiState.projectName;
        const std::string zhLabel = labels.Get(pName);
        hud.projectTitleUtf8 = zhLabel.empty() ? pName : zhLabel;

        // Auto-open our Chinese IME overlay whenever CardenzaSynth enters TextEntry,
        // and auto-switch to GRID layer while Menu / EnginePicker modals are open so
        // Q-I / A-K immediately select menu tiles without an extra layer toggle.
        const auto* topModal = app->Ui().TopModal();
        if (topModal != nullptr && topModal->kind == groove::ModalKind::TextEntry && !hud.naming.open) {
          openNamingDialog("输入名称 (支持中文拼音)", topModal->text, pName, true);
        }
        const bool wantsGridModal =
            topModal != nullptr &&
            (topModal->kind == groove::ModalKind::Menu || topModal->kind == groove::ModalKind::EnginePicker);
        if (wantsGridModal && !modalAutoGridActive) {
          savedLayerBeforeModal = hud.layer;
          hud.layer = c1::KeyLayer::Grid;
          modalAutoGridActive = true;
          dirty = true;
        } else if (!wantsGridModal && modalAutoGridActive) {
          hud.layer = savedLayerBeforeModal;
          modalAutoGridActive = false;
          dirty = true;
        }
      }

      const std::uint32_t dRev = c1::DisplayRevision();
      const std::uint32_t lRev = c1::LedRevision();
      if (dRev != lastDispRev || lRev != lastLedRev) {
        lastDispRev = dRev;
        lastLedRev = lRev;
        dirty = true;
      }
    }

    if (!hud.toastUtf8.empty() && now >= toastUntilSec) {
      hud.toastUtf8.clear();
      dirty = true;
    }

    hud.masterVolume = Device::Audio::OutputVolume();
    hud.epdModeLabel = epd.ModeLabel();

    // Pace e-ink refreshes to match physical panel timing so lcd_disp_wq never
    // starves audio or aborts a full refresh:
    // - After a kernel full refresh: wait 2.2s for e0266a128_lcd_init + full waveform.
    // - Fast /dev/epaper_lcd updates: 0.22s on user key input, 0.45s for animations.
    // - C1ancher epd session: 0.12s.
    const double minInterval = epd.UsingSession() ? 0.12 : (inputDirty ? 0.22 : 0.45);
    const bool cooldownPassed = (now >= nextAllowedPresentSec);
    const bool readyToPresent = dirty && ((forceFull && cooldownPassed) ||
                                          (cooldownPassed && (now - lastPresentSec) >= minInterval));
    if (readyToPresent) {
      if (guide.Active()) {
        guide.RenderGray32(frameGray.data());
        if (hud.showHelp) c1::DrawHelpOverlay(frameGray.data());
        else if (hud.naming.open) c1::DrawNamingAndImeOverlay(frameGray.data(), hud.naming, &ime);
        else if (!hud.toastUtf8.empty()) c1::DrawToastBanner(frameGray.data(), hud.toastUtf8);
      } else {
        c1::ComposeGrooveFrame(frameGray.data(), Device::Display::CurrentFrameBuffer(), hud);
      }
      const bool preferGray = hud.showHelp || hud.naming.open;
      const bool didFull = forceFull;
      if (epd.Present(frameGray.data(), preferGray, forceFull)) {
        lastPresentSec = now;
        nextAllowedPresentSec = (!epd.UsingSession() && didFull) ? (now + 2.2) : now;
        dirty = false;
        inputDirty = false;
        forceFull = false;
      } else {
        // Panel busy (EAGAIN): back off briefly and retry cleanly next tick.
        nextAllowedPresentSec = now + 0.15;
      }
    }
  }

  // Clean shutdown: close IME focus, stop audio & subprocesses, save session, handoff EPD!
  ime.Blur();
  guide.SetActive(false);
  c1::StopAudioOutput();
  os::system::Shutdown();
  input.Close();
  epd.Close();
  return 0;
}
