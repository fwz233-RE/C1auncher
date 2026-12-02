#include "c1_audio.h"

#include "Devices/Cardenza/CardenzaHAL/mic/gain.h"
#include "Devices/Device.h"
#include "Devices/DeviceAudio.h"
#include "system/settings_logic.h"

#include <algorithm>
#include <array>
#include <atomic>
#include <cmath>
#include <csignal>
#include <cstdio>
#include <cstring>
#include <errno.h>
#include <fcntl.h>
#include <fstream>
#include <mutex>
#include <poll.h>
#include <sched.h>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>
#include <vector>

namespace {

constexpr double kPi = 3.14159265358979323846;
constexpr std::uint32_t kSynthSampleRate = device::kDefaultSynthAudioSampleRate;  // 44100 Hz

// ---- Lightweight polyphonic synth for the Music Box interactive guide ----
// Ports the exact timbre palette from cardenza.203.io's guide-anim.js (bell, piano,
// chord triad, warm LP saw bass, pitch-swept kick, bandpass snare, highpass hi-hat).
struct GuideVoice {
  bool active = false;
  c1::GuideVoiceKind kind = c1::GuideVoiceKind::Bell;
  float phase1 = 0.0f;
  float phase2 = 0.0f;
  float phase3 = 0.0f;
  float freq1 = 440.0f;
  float freq2 = 0.0f;
  float freq3 = 0.0f;
  float env = 0.0f;
  float envDecay = 0.9995f;
  float env2 = 0.0f;
  float env2Decay = 0.9990f;
  float gain = 0.35f;
  float lpState = 0.0f;
  float hpState = 0.0f;
  float prevNoise = 0.0f;
  std::uint32_t age = 0;
  std::uint32_t maxSamples = 44100;
};

struct GuideEvent {
  c1::GuideVoiceKind kind = c1::GuideVoiceKind::Bell;
  int midiNote = 60;
  float velocity = 1.0f;
};

constexpr std::size_t kGuideEventCap = 64;
std::array<GuideEvent, kGuideEventCap> g_guideQueue{};
std::atomic<std::size_t> g_guideHead{0};
std::atomic<std::size_t> g_guideTail{0};
std::atomic<bool> g_guideSilenceReq{false};

constexpr std::size_t kMaxGuideVoices = 16;
std::array<GuideVoice, kMaxGuideVoices> g_guideVoices{};
std::uint32_t g_noiseSeed = 0x12345678u;

inline float NextNoise() {
  g_noiseSeed = g_noiseSeed * 1664525u + 1013904223u;
  return static_cast<float>(static_cast<std::int32_t>(g_noiseSeed)) * (1.0f / 2147483648.0f);
}

inline float MidiToHz(int midi) {
  return 440.0f * std::pow(2.0f, static_cast<float>(midi - 69) / 12.0f);
}

void SpawnGuideVoice(const GuideEvent& ev) {
  // Pick an inactive voice, or steal the oldest.
  std::size_t slot = 0;
  std::uint32_t oldest = 0;
  bool foundFree = false;
  for (std::size_t i = 0; i < kMaxGuideVoices; ++i) {
    if (!g_guideVoices[i].active) {
      slot = i;
      foundFree = true;
      break;
    }
    if (g_guideVoices[i].age >= oldest) {
      oldest = g_guideVoices[i].age;
      slot = i;
    }
  }
  (void)foundFree;

  GuideVoice& v = g_guideVoices[slot];
  v = GuideVoice{};
  v.active = true;
  v.kind = ev.kind;
  v.age = 0;
  const float sr = static_cast<float>(kSynthSampleRate);
  const float f = MidiToHz(ev.midiNote);
  const float vel = std::clamp(ev.velocity, 0.05f, 1.0f);

  switch (ev.kind) {
    case c1::GuideVoiceKind::Bell:
      // Music box tine: fundamental + 2.76x metallic partial + 5.4x shimmer
      v.freq1 = f;
      v.freq2 = f * 2.76f;
      v.freq3 = f * 5.40f;
      v.env = 1.0f;
      v.envDecay = std::exp(-5.5f / (1.15f * sr));
      v.env2 = 1.0f;
      v.env2Decay = std::exp(-7.0f / (0.32f * sr));
      v.gain = 0.34f * vel;
      v.maxSamples = static_cast<std::uint32_t>(1.25f * sr);
      break;
    case c1::GuideVoiceKind::Piano:
      v.freq1 = f;
      v.freq2 = f * 2.0f;
      v.freq3 = f * 3.0f;
      v.env = 1.0f;
      v.envDecay = std::exp(-5.5f / (0.65f * sr));
      v.env2 = 1.0f;
      v.env2Decay = std::exp(-7.0f / (0.25f * sr));
      v.gain = 0.32f * vel;
      v.maxSamples = static_cast<std::uint32_t>(0.75f * sr);
      break;
    case c1::GuideVoiceKind::Chord:
      // Major triad (root, +4, +7 semitones)
      v.freq1 = f;
      v.freq2 = MidiToHz(ev.midiNote + 4) * 1.0017f;
      v.freq3 = MidiToHz(ev.midiNote + 7) * 1.0035f;
      v.env = 1.0f;
      v.envDecay = std::exp(-5.0f / (0.85f * sr));
      v.gain = 0.14f * vel;
      v.maxSamples = static_cast<std::uint32_t>(0.90f * sr);
      break;
    case c1::GuideVoiceKind::Bass:
      v.freq1 = f;
      v.env = 1.0f;
      v.envDecay = std::exp(-5.0f / (0.35f * sr));
      v.gain = 0.32f * vel;
      v.maxSamples = static_cast<std::uint32_t>(0.40f * sr);
      break;
    case c1::GuideVoiceKind::Kick:
      v.freq1 = 165.0f;  // Mid-punchy kick audible on C1-Slim's small speaker
      v.freq2 = 46.0f;
      v.env = 1.0f;
      v.envDecay = std::exp(-6.0f / (0.28f * sr));
      v.env2 = 1.0f;
      v.env2Decay = std::exp(-14.0f / (0.14f * sr));
      v.gain = 0.50f * vel;
      v.maxSamples = static_cast<std::uint32_t>(0.30f * sr);
      break;
    case c1::GuideVoiceKind::Snare:
      v.freq1 = 195.0f;
      v.env = 1.0f;
      v.envDecay = std::exp(-6.5f / (0.16f * sr));
      v.gain = 0.34f * vel;
      v.maxSamples = static_cast<std::uint32_t>(0.20f * sr);
      break;
    case c1::GuideVoiceKind::Hat:
      v.env = 1.0f;
      v.envDecay = std::exp(-7.0f / (0.055f * sr));
      v.gain = 0.22f * vel;
      v.maxSamples = static_cast<std::uint32_t>(0.07f * sr);
      break;
  }
}

void DrainGuideQueue() {
  if (g_guideSilenceReq.exchange(false, std::memory_order_acq_rel)) {
    for (auto& v : g_guideVoices) v.active = false;
  }
  while (true) {
    const std::size_t head = g_guideHead.load(std::memory_order_relaxed);
    const std::size_t tail = g_guideTail.load(std::memory_order_acquire);
    if (head == tail) break;
    const GuideEvent ev = g_guideQueue[head];
    g_guideHead.store((head + 1) % kGuideEventCap, std::memory_order_release);
    SpawnGuideVoice(ev);
  }
}

inline float TriWave(float p) {
  return 4.0f * std::fabs(p - 0.5f) - 1.0f;
}

// 2048-entry linearly interpolated sine LUT (8 KiB) — zero libm trig calls in the audio thread!
constexpr std::size_t kSineLutSize = 2048;
struct SineLut {
  std::array<float, kSineLutSize + 1> tbl{};
  SineLut() {
    for (std::size_t i = 0; i <= kSineLutSize; ++i) {
      tbl[i] = static_cast<float>(
          std::sin(2.0 * kPi * static_cast<double>(i) / static_cast<double>(kSineLutSize)));
    }
  }
};
const SineLut g_sineLut{};

inline float FastSin(float phase01) {
  const float pos = phase01 * static_cast<float>(kSineLutSize);
  const std::size_t idx = static_cast<std::size_t>(pos) & (kSineLutSize - 1);
  const float frac = pos - static_cast<float>(static_cast<std::size_t>(pos));
  return g_sineLut.tbl[idx] + (g_sineLut.tbl[idx + 1] - g_sineLut.tbl[idx]) * frac;
}

inline float SoftClip(float x) {
  return x / (1.0f + 0.40f * std::fabs(x));
}

inline void WrapPhase(float& p) {
  if (p >= 1.0f) {
    p -= 1.0f;
    if (p >= 1.0f) p -= static_cast<float>(static_cast<int>(p));
  }
}

void MixGuideVoices(std::int16_t* stereoOut, std::size_t frameCount) {
  DrainGuideQueue();
  bool anyActive = false;
  for (const auto& v : g_guideVoices) {
    if (v.active) {
      anyActive = true;
      break;
    }
  }
  if (!anyActive) return;

  const float invSr = 1.0f / static_cast<float>(kSynthSampleRate);

  for (std::size_t i = 0; i < frameCount; ++i) {
    float acc = 0.0f;
    for (auto& v : g_guideVoices) {
      if (!v.active) continue;
      // Soft 4 ms attack ramp to eliminate clicks.
      const float attack = v.age < 176u ? (static_cast<float>(v.age) / 176.0f) : 1.0f;
      float s = 0.0f;
      switch (v.kind) {
        case c1::GuideVoiceKind::Bell: {
          const float s1 = FastSin(v.phase1);
          const float s2 = FastSin(v.phase2) * 0.24f * v.env2;
          const float s3 = FastSin(v.phase3) * 0.10f * v.env2 * v.env2;
          s = (s1 + s2 + s3) * v.env * attack;
          v.phase1 += v.freq1 * invSr;
          v.phase2 += v.freq2 * invSr;
          v.phase3 += v.freq3 * invSr;
          break;
        }
        case c1::GuideVoiceKind::Piano: {
          const float s1 = TriWave(v.phase1);
          const float s2 = FastSin(v.phase2) * 0.22f * v.env2;
          s = (s1 + s2) * v.env * attack;
          v.phase1 += v.freq1 * invSr;
          v.phase2 += v.freq2 * invSr;
          break;
        }
        case c1::GuideVoiceKind::Chord: {
          s = (TriWave(v.phase1) + TriWave(v.phase2) + TriWave(v.phase3)) * v.env * attack;
          v.phase1 += v.freq1 * invSr;
          v.phase2 += v.freq2 * invSr;
          v.phase3 += v.freq3 * invSr;
          break;
        }
        case c1::GuideVoiceKind::Bass: {
          const float saw = 2.0f * v.phase1 - 1.0f;
          v.lpState += 0.08f * (saw - v.lpState);
          s = v.lpState * v.env * attack;
          v.phase1 += v.freq1 * invSr;
          break;
        }
        case c1::GuideVoiceKind::Kick: {
          const float freq = v.freq2 + (v.freq1 - v.freq2) * v.env2;
          const float click = v.age < 90u ? (NextNoise() * 0.20f * (1.0f - static_cast<float>(v.age) / 90.0f)) : 0.0f;
          s = (FastSin(v.phase1) + click) * v.env;
          v.phase1 += freq * invSr;
          break;
        }
        case c1::GuideVoiceKind::Snare: {
          const float n = NextNoise();
          const float hp = n - v.prevNoise;
          v.prevNoise = n;
          v.lpState += 0.35f * (hp - v.lpState);
          const float body = FastSin(v.phase1) * 0.32f * v.env;
          s = (v.lpState * 0.80f + body) * v.env;
          v.phase1 += v.freq1 * invSr;
          break;
        }
        case c1::GuideVoiceKind::Hat: {
          const float n = NextNoise();
          const float hp = n - v.prevNoise;
          v.prevNoise = n;
          s = hp * v.env;
          break;
        }
      }
      WrapPhase(v.phase1);
      WrapPhase(v.phase2);
      WrapPhase(v.phase3);
      v.env *= v.envDecay;
      v.env2 *= v.env2Decay;
      ++v.age;
      if (v.age >= v.maxSamples || v.env < 0.0005f) {
        v.active = false;
      }
      acc += s * v.gain;
    }

    // Soft-limit polyphonic chime sum so C1-Slim's small speaker never clips or buzzes.
    const std::int32_t add = static_cast<std::int32_t>(SoftClip(acc) * 12000.0f);
    const std::int32_t l = std::clamp<std::int32_t>(static_cast<std::int32_t>(stereoOut[2 * i]) + add, -32768, 32767);
    const std::int32_t r = std::clamp<std::int32_t>(static_cast<std::int32_t>(stereoOut[2 * i + 1]) + add, -32768, 32767);
    stereoOut[2 * i] = static_cast<std::int16_t>(l);
    stereoOut[2 * i + 1] = static_cast<std::int16_t>(r);
  }
}

// ---- Core CardenzaSynth audio provider & ALSA aplay/arecord bridge ----
std::mutex g_providerMutex;
device::SynthAudioRenderProvider g_audioProvider{};
std::atomic<std::uint8_t> g_outputVolume{72};  // Clean speaker headroom on C1-Slim (ES8326)
std::atomic<int> g_inputGainDb{0};
std::atomic<bool> g_synthMixMuted{false};

std::mutex g_configMutex;
c1::AudioConfig g_audioConfig{};

std::mutex g_timingMutex;
Device::Audio::RenderTiming g_timing{};

// Output pump state
std::mutex g_pumpMutex;
std::atomic<bool> g_pumpRunning{false};
std::thread g_pumpThread;
pid_t g_aplayPid = -1;
int g_aplayPipeFd = -1;

// Capture state (/usr/bin/arecord)
std::mutex g_captureMutex;
bool g_captureRunning = false;
pid_t g_arecordPid = -1;
int g_arecordPipeFd = -1;
bool g_captureHasCarry = false;
std::uint8_t g_captureCarryByte = 0;
float g_captureDcPrevIn = 0.0f;
float g_captureDcPrevOut = 0.0f;
Device::Audio::InputStreamInfo g_inputInfo{
    48000,
    Device::Audio::kInputChannels,
    Device::Audio::kInputBitsPerSample,
};

device::SynthAudioRenderProvider CurrentProvider() {
  std::lock_guard<std::mutex> lock(g_providerMutex);
  return g_audioProvider;
}

float OutputLinearGain() {
  const int level = g_outputVolume.load(std::memory_order_relaxed);
  if (level <= 0) return 0.0f;
  // C1-Slim's small 0.5W speaker clips hard above ~16,000 PCM; cap top scale near 0.54
  // (matching Pinao's clean speaker ceiling) so both Guide and 4-track Groovebox stay crisp.
  const float norm = static_cast<float>(level) / static_cast<float>(Device::Audio::kMaxOutputVolume);
  return (norm * norm * 0.50f + norm * 0.50f) * 0.54f;
}

void ApplyGain(std::int16_t* samples, std::size_t count) {
  const std::int32_t q15 = static_cast<std::int32_t>(OutputLinearGain() * 32768.0f + 0.5f);
  if (q15 <= 0) {
    std::memset(samples, 0, count * sizeof(std::int16_t));
    return;
  }
  for (std::size_t i = 0; i < count; ++i) {
    const std::int32_t scaled = (static_cast<std::int32_t>(samples[i]) * q15) >> 15;
    samples[i] = static_cast<std::int16_t>(std::clamp<std::int32_t>(scaled, -32768, 32767));
  }
}

void SpawnAplay(const c1::AudioConfig& cfg, pid_t& outPid, int& outWriteFd) {
  outPid = -1;
  outWriteFd = -1;
  if (access(cfg.aplayPath.c_str(), X_OK) != 0) return;

  int fds[2] = {-1, -1};
  if (pipe(fds) != 0) return;

#ifdef F_SETPIPE_SZ
  // 16 KiB pipe (~85 ms at 48kHz stereo S16_LE): protects against single-core e-ink IRQ bursts
  // while keeping interactive latency responsive.
  (void)fcntl(fds[1], F_SETPIPE_SZ, 16384);
#endif
  (void)fcntl(fds[1], F_SETFD, FD_CLOEXEC);

  const pid_t pid = fork();
  if (pid < 0) {
    close(fds[0]);
    close(fds[1]);
    return;
  }
  if (pid == 0) {
    dup2(fds[0], STDIN_FILENO);
    close(fds[0]);
    close(fds[1]);
    int devnull = open("/dev/null", O_WRONLY);
    if (devnull >= 0) {
      dup2(devnull, STDOUT_FILENO);
      dup2(devnull, STDERR_FILENO);
      close(devnull);
    }
    char rateBuf[16];
    std::snprintf(rateBuf, sizeof(rateBuf), "%u", cfg.outputRate);
    execl(cfg.aplayPath.c_str(), cfg.aplayPath.c_str(),
          "-q", "-D", cfg.alsaDevice.c_str(),
          "-B", "64000", "-R", "0", "-T", "500000",
          "-f", "S16_LE", "-r", rateBuf, "-c", "2", "-t", "raw",
          static_cast<char*>(nullptr));
    _exit(127);
  }

  close(fds[0]);
  outPid = pid;
  outWriteFd = fds[1];
}

void KillChild(pid_t& pid, int& fd) {
  if (fd >= 0) {
    close(fd);
    fd = -1;
  }
  if (pid > 0) {
    kill(pid, SIGTERM);
    int status = 0;
    for (int i = 0; i < 20; ++i) {
      if (waitpid(pid, &status, WNOHANG) == pid) {
        pid = -1;
        return;
      }
      usleep(5000);
    }
    kill(pid, SIGKILL);
    (void)waitpid(pid, &status, 0);
    pid = -1;
  }
}

void AudioPumpLoop(c1::AudioConfig cfg) {
  // Elevate audio thread priority modestly when permitted so EPD refreshes never cause xruns.
  struct sched_param sp {};
  sp.sched_priority = 15;
  (void)pthread_setschedparam(pthread_self(), SCHED_FIFO, &sp);

  constexpr std::size_t kOutFrames = 512;
  const double ratio = static_cast<double>(kSynthSampleRate) / static_cast<double>(cfg.outputRate);
  std::vector<std::int16_t> inBuf(2 * (kOutFrames + 64), 0);
  std::array<std::int16_t, 2 * kOutFrames> outBuf{};

  double phase = 0.0;
  std::int16_t lastL = 0, lastR = 0;
  std::vector<std::int16_t> fifo;
  fifo.reserve(2 * 1024);

  while (g_pumpRunning.load(std::memory_order_acquire)) {
    const int fd = g_aplayPipeFd;
    if (fd < 0) break;

    const auto t0 = std::chrono::steady_clock::now();

    if (cfg.outputRate == kSynthSampleRate) {
      c1::RenderMixedAudio44k(outBuf.data(), kOutFrames);
    } else {
      // Resample 44100 Hz -> cfg.outputRate (e.g. 48000 Hz) via clean linear interpolation.
      const std::size_t neededIn = static_cast<std::size_t>(std::ceil(phase + static_cast<double>(kOutFrames) * ratio)) + 2;
      if (fifo.size() / 2 < neededIn) {
        const std::size_t toRender = neededIn - fifo.size() / 2;
        if (inBuf.size() < 2 * toRender) inBuf.resize(2 * toRender);
        c1::RenderMixedAudio44k(inBuf.data(), toRender);
        fifo.insert(fifo.end(), inBuf.begin(), inBuf.begin() + static_cast<std::ptrdiff_t>(2 * toRender));
      }

      const std::size_t avail = fifo.size() / 2;
      for (std::size_t i = 0; i < kOutFrames; ++i) {
        const std::size_t idx = static_cast<std::size_t>(phase);
        const float frac = static_cast<float>(phase - static_cast<double>(idx));
        const std::int16_t l0 = (idx == 0) ? lastL : fifo[2 * (idx - 1)];
        const std::int16_t r0 = (idx == 0) ? lastR : fifo[2 * (idx - 1) + 1];
        const std::size_t idx1 = std::min(idx, avail - 1);
        const std::int16_t l1 = fifo[2 * idx1];
        const std::int16_t r1 = fifo[2 * idx1 + 1];
        outBuf[2 * i] = static_cast<std::int16_t>(l0 + (l1 - l0) * frac);
        outBuf[2 * i + 1] = static_cast<std::int16_t>(r0 + (r1 - r0) * frac);
        phase += ratio;
      }

      const std::size_t consumed = static_cast<std::size_t>(phase);
      if (consumed > 0 && consumed <= avail) {
        lastL = fifo[2 * (consumed - 1)];
        lastR = fifo[2 * (consumed - 1) + 1];
        fifo.erase(fifo.begin(), fifo.begin() + static_cast<std::ptrdiff_t>(2 * consumed));
        phase -= static_cast<double>(consumed);
      }
    }

    const auto t1 = std::chrono::steady_clock::now();
    const auto renderUs = static_cast<std::uint32_t>(
        std::chrono::duration_cast<std::chrono::microseconds>(t1 - t0).count());
    {
      std::lock_guard<std::mutex> lock(g_timingMutex);
      g_timing.blocks += 1;
      g_timing.renderMicros += renderUs;
      if (renderUs > g_timing.longestRenderMicros) g_timing.longestRenderMicros = renderUs;
      if (renderUs > (kOutFrames * 1000000u) / cfg.outputRate) g_timing.overruns += 1;
    }

    const std::uint8_t* ptr = reinterpret_cast<const std::uint8_t*>(outBuf.data());
    std::size_t remaining = outBuf.size() * sizeof(std::int16_t);
    while (remaining > 0 && g_pumpRunning.load(std::memory_order_acquire)) {
      const ssize_t written = write(fd, ptr, remaining);
      if (written > 0) {
        ptr += written;
        remaining -= static_cast<std::size_t>(written);
      } else if (written < 0 && errno == EINTR) {
        continue;
      } else {
        g_pumpRunning.store(false, std::memory_order_release);
        return;
      }
    }
  }
}

}  // namespace

namespace c1 {

void ConfigureAudio(const AudioConfig& config) {
  {
    std::lock_guard<std::mutex> lock(g_configMutex);
    g_audioConfig = config;
  }
  {
    std::lock_guard<std::mutex> capLock(g_captureMutex);
    g_inputInfo.sampleRate = config.outputRate;
  }
}

bool StartAudioOutput() {
  std::lock_guard<std::mutex> lock(g_pumpMutex);
  if (g_pumpRunning.load(std::memory_order_acquire)) return true;

  AudioConfig cfg;
  {
    std::lock_guard<std::mutex> cfgLock(g_configMutex);
    cfg = g_audioConfig;
  }
  if (!cfg.enableOutput) return false;

  SpawnAplay(cfg, g_aplayPid, g_aplayPipeFd);
  if (g_aplayPipeFd < 0) return false;

  g_pumpRunning.store(true, std::memory_order_release);
  g_pumpThread = std::thread(AudioPumpLoop, cfg);
  return true;
}

void StopAudioOutput() {
  std::lock_guard<std::mutex> lock(g_pumpMutex);
  g_pumpRunning.store(false, std::memory_order_release);
  if (g_aplayPipeFd >= 0) {
    close(g_aplayPipeFd);
    g_aplayPipeFd = -1;
  }
  if (g_pumpThread.joinable()) {
    g_pumpThread.join();
  }
  KillChild(g_aplayPid, g_aplayPipeFd);
}

bool IsAudioOutputRunning() {
  return g_pumpRunning.load(std::memory_order_acquire);
}

void SetSynthMixMuted(bool muted) {
  g_synthMixMuted.store(muted, std::memory_order_relaxed);
}

void TriggerGuideVoice(GuideVoiceKind kind, int midiNote, float velocity) {
  const std::size_t tail = g_guideTail.load(std::memory_order_relaxed);
  const std::size_t next = (tail + 1) % kGuideEventCap;
  if (next == g_guideHead.load(std::memory_order_acquire)) return;  // drop on overflow
  g_guideQueue[tail] = GuideEvent{kind, midiNote, velocity};
  g_guideTail.store(next, std::memory_order_release);
}

void SilenceGuideVoices() {
  g_guideSilenceReq.store(true, std::memory_order_release);
}

void RenderMixedAudio44k(std::int16_t* stereoOut, std::size_t frameCount) {
  if (stereoOut == nullptr || frameCount == 0) return;
  if (g_synthMixMuted.load(std::memory_order_relaxed)) {
    std::memset(stereoOut, 0, frameCount * 2 * sizeof(std::int16_t));
  } else {
    CurrentProvider().RenderStereo(stereoOut, frameCount);
  }
  MixGuideVoices(stereoOut, frameCount);
  ApplyGain(stereoOut, frameCount * 2);
}

bool WriteStereoWav(const std::string& path, const std::int16_t* stereoSamples,
                    std::size_t frameCount, std::uint32_t sampleRate) {
  std::ofstream f(path, std::ios::binary | std::ios::trunc);
  if (!f) return false;
  const std::uint32_t dataBytes = static_cast<std::uint32_t>(frameCount * 4);
  const std::uint32_t riffSize = 36 + dataBytes;
  const std::uint16_t audioFormat = 1;
  const std::uint16_t channels = 2;
  const std::uint32_t byteRate = sampleRate * 4;
  const std::uint16_t blockAlign = 4;
  const std::uint16_t bitsPerSample = 16;
  const std::uint32_t fmtSize = 16;

  auto put32 = [&](std::uint32_t v) {
    char b[4] = {
        static_cast<char>(v & 0xffu),
        static_cast<char>((v >> 8) & 0xffu),
        static_cast<char>((v >> 16) & 0xffu),
        static_cast<char>((v >> 24) & 0xffu),
    };
    f.write(b, 4);
  };
  auto put16 = [&](std::uint16_t v) {
    char b[2] = {static_cast<char>(v & 0xffu), static_cast<char>((v >> 8) & 0xffu)};
    f.write(b, 2);
  };

  f.write("RIFF", 4);
  put32(riffSize);
  f.write("WAVE", 4);
  f.write("fmt ", 4);
  put32(fmtSize);
  put16(audioFormat);
  put16(channels);
  put32(sampleRate);
  put32(byteRate);
  put16(blockAlign);
  put16(bitsPerSample);
  f.write("data", 4);
  put32(dataBytes);
  f.write(reinterpret_cast<const char*>(stereoSamples), static_cast<std::streamsize>(dataBytes));
  return f.good();
}

}  // namespace c1

namespace Device::Audio {

void SetOutputVolume(std::uint8_t level) {
  g_outputVolume.store(std::min(level, kMaxOutputVolume), std::memory_order_relaxed);
}

std::uint8_t OutputVolume() {
  return g_outputVolume.load(std::memory_order_relaxed);
}

float OutputVolumeDb(std::uint8_t level) {
  return CardenzaHAL::Settings::detail::VolumeDb(level);
}

std::uint8_t LegacyOutputVolume(std::uint8_t level) {
  return static_cast<std::uint8_t>(CardenzaHAL::Settings::detail::LegacyVolumeFromLevel(level));
}

void SetInputGain(int gainDb) {
  g_inputGainDb.store(std::clamp(gainDb, CardenzaHAL::Mic::kMinGainDb, CardenzaHAL::Mic::kMaxGainDb),
                      std::memory_order_relaxed);
}

int InputGain() {
  return g_inputGainDb.load(std::memory_order_relaxed);
}

InputStreamInfo InputInfo() {
  std::lock_guard<std::mutex> lock(g_captureMutex);
  return g_inputInfo;
}

InputStatus StartInput() {
  std::lock_guard<std::mutex> lock(g_captureMutex);
  if (g_captureRunning) return InputStatus::Ready;

  c1::AudioConfig cfg;
  {
    std::lock_guard<std::mutex> cfgLock(g_configMutex);
    cfg = g_audioConfig;
  }
  if (!cfg.enableOutput || access(cfg.arecordPath.c_str(), X_OK) != 0) {
    return InputStatus::NotReady;
  }

  int fds[2] = {-1, -1};
  if (pipe(fds) != 0) return InputStatus::NotReady;
  (void)fcntl(fds[0], F_SETFL, O_NONBLOCK);
  (void)fcntl(fds[0], F_SETFD, FD_CLOEXEC);

  const pid_t pid = fork();
  if (pid < 0) {
    close(fds[0]);
    close(fds[1]);
    return InputStatus::NotReady;
  }
  if (pid == 0) {
    dup2(fds[1], STDOUT_FILENO);
    close(fds[0]);
    close(fds[1]);
    int devnull = open("/dev/null", O_RDWR);
    if (devnull >= 0) {
      dup2(devnull, STDIN_FILENO);
      dup2(devnull, STDERR_FILENO);
      close(devnull);
    }
    char rateBuf[16];
    std::snprintf(rateBuf, sizeof(rateBuf), "%u", cfg.outputRate);
    execl(cfg.arecordPath.c_str(), cfg.arecordPath.c_str(),
          "-q", "-D", cfg.alsaDevice.c_str(),
          "-f", "S16_LE", "-r", rateBuf, "-c", "1", "-t", "raw",
          static_cast<char*>(nullptr));
    _exit(127);
  }
  close(fds[1]);
  g_arecordPid = pid;
  g_arecordPipeFd = fds[0];
  g_captureRunning = true;
  g_captureHasCarry = false;
  g_captureCarryByte = 0;
  g_captureDcPrevIn = 0.0f;
  g_captureDcPrevOut = 0.0f;
  g_inputInfo = InputStreamInfo{cfg.outputRate, 1, 16};
  return InputStatus::Ready;
}

void StopInput() {
  std::lock_guard<std::mutex> lock(g_captureMutex);
  g_captureRunning = false;
  g_captureHasCarry = false;
  g_captureCarryByte = 0;
  g_captureDcPrevIn = 0.0f;
  g_captureDcPrevOut = 0.0f;
  KillChild(g_arecordPid, g_arecordPipeFd);
}

InputStatus ReadInputFrames(std::int16_t* destination,
                            std::size_t frameCount,
                            std::size_t& framesRead,
                            std::uint32_t timeoutMs) {
  framesRead = 0;
  if (destination == nullptr && frameCount != 0) return InputStatus::InvalidArgument;
  std::lock_guard<std::mutex> lock(g_captureMutex);
  if (!g_captureRunning || g_arecordPipeFd < 0) return InputStatus::NotReady;
  if (frameCount == 0) return InputStatus::Ready;

  if (timeoutMs > 0) {
    struct pollfd pfd {};
    pfd.fd = g_arecordPipeFd;
    pfd.events = POLLIN;
    (void)poll(&pfd, 1, static_cast<int>(timeoutMs));
  }

  // Maintain 2-byte S16_LE sample framing across arbitrary pipe read boundaries!
  auto* dstBytes = reinterpret_cast<std::uint8_t*>(destination);
  std::size_t prefix = 0;
  if (g_captureHasCarry) {
    dstBytes[0] = g_captureCarryByte;
    g_captureHasCarry = false;
    prefix = 1;
  }
  const std::size_t maxReadBytes = frameCount * sizeof(std::int16_t) - prefix;
  const ssize_t n = read(g_arecordPipeFd, dstBytes + prefix, maxReadBytes);
  std::size_t totalBytes = prefix;
  if (n > 0) {
    totalBytes += static_cast<std::size_t>(n);
  }
  if ((totalBytes & 1u) != 0u) {
    g_captureCarryByte = dstBytes[totalBytes - 1];
    g_captureHasCarry = true;
    totalBytes -= 1;
  }
  framesRead = totalBytes / sizeof(std::int16_t);
  if (framesRead > 0) {
    // 1. Apply CardenzaHAL mic gain (Q12).
    CardenzaHAL::Mic::ApplyGainQ12(
        destination, framesRead,
        CardenzaHAL::Mic::GainQ12(g_inputGainDb.load(std::memory_order_relaxed)));
    // 2. Remove ES8326 mic DC offset (first-order HPF, fc ~38 Hz at 48 kHz) so loop points never click.
    for (std::size_t i = 0; i < framesRead; ++i) {
      const float x = static_cast<float>(destination[i]);
      const float y = x - g_captureDcPrevIn + 0.995f * g_captureDcPrevOut;
      g_captureDcPrevIn = x;
      g_captureDcPrevOut = y;
      destination[i] = static_cast<std::int16_t>(std::clamp(y, -32767.0f, 32767.0f));
    }
  }
  return InputStatus::Ready;
}

std::size_t ReadComputerAudio(std::int16_t*, std::size_t) { return 0; }

RenderTiming Timing() {
  std::lock_guard<std::mutex> lock(g_timingMutex);
  RenderTiming out = g_timing;
  g_timing.longestRenderMicros = 0;
  return out;
}

}  // namespace Device::Audio

namespace device {

void SetSynthAudioRenderProvider(SynthAudioRenderProvider provider) {
  std::lock_guard<std::mutex> lock(g_providerMutex);
  g_audioProvider = provider;
}

SynthAudioPipelineBinding ConnectSynthAudioPipeline(std::size_t engineIndex) {
  SynthAudioPipelineBinding binding;
  binding.engineIndex = engineIndex;
  const bool started = c1::StartAudioOutput();
  binding.connected = started;
  binding.hasNativeOutput = started;
  binding.backendName = started ? "c1slim-aplay-pipe" : "c1slim-headless";
  return binding;
}

}  // namespace device
