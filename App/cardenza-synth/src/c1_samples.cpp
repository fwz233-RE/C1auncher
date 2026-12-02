#include "c1_samples.h"

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <ctime>
#include <filesystem>
#include <fstream>
#include <unistd.h>
#include <vector>

namespace c1 {

namespace {

constexpr double kPi = 3.14159265358979323846;
constexpr std::uint32_t kRate = 44100;
constexpr double kC4Hz = 261.6255653005986;  // MIDI 60 (Cardenza Sampler root note)

inline double SoftLimit(double x) {
  return x / (1.0 + 0.35 * std::fabs(x));
}

void ApplyFadeOut(std::vector<std::int16_t>& buf, std::size_t fadeFrames) {
  const std::size_t n = buf.size();
  const std::size_t f = std::min(n, fadeFrames);
  for (std::size_t i = 0; i < f; ++i) {
    const double gain = static_cast<double>(f - 1 - i) / static_cast<double>(f);
    buf[n - f + i] = static_cast<std::int16_t>(static_cast<double>(buf[n - f + i]) * gain);
  }
}

std::vector<std::int16_t> SynthMusicBoxC4() {
  const std::size_t frames = static_cast<std::size_t>(1.5 * kRate);
  std::vector<std::int16_t> out(frames, 0);
  // Metallic music-box tine at C5 (523.25 Hz sounds sparkling across Sampler keyboard)
  const double f = kC4Hz * 2.0;
  for (std::size_t i = 0; i < frames; ++i) {
    const double t = static_cast<double>(i) / static_cast<double>(kRate);
    const double attack = (i < 110) ? (static_cast<double>(i) / 110.0) : 1.0;
    const double env1 = std::exp(-t * 3.1);
    const double env2 = std::exp(-t * 11.0);
    const double env3 = std::exp(-t * 24.0);
    const double s = std::sin(2.0 * kPi * f * t) * env1 +
                     0.30 * std::sin(2.0 * kPi * f * 2.76 * t) * env2 +
                     0.14 * std::sin(2.0 * kPi * f * 5.40 * t) * env3;
    out[i] = static_cast<std::int16_t>(std::clamp(SoftLimit(s * attack * 0.78) * 26000.0, -32767.0, 32767.0));
  }
  ApplyFadeOut(out, 441);
  return out;
}

std::vector<std::int16_t> SynthKalimbaC4() {
  const std::size_t frames = static_cast<std::size_t>(1.2 * kRate);
  std::vector<std::int16_t> out(frames, 0);
  const double f = kC4Hz;
  std::uint32_t rng = 0x51a7c4u;
  for (std::size_t i = 0; i < frames; ++i) {
    const double t = static_cast<double>(i) / static_cast<double>(kRate);
    const double attack = (i < 90) ? (static_cast<double>(i) / 90.0) : 1.0;
    rng = rng * 1664525u + 1013904223u;
    const double noise = static_cast<double>(static_cast<std::int32_t>(rng)) / 2147483648.0;
    const double thumb = noise * std::exp(-t * 160.0) * 0.25;
    const double body = std::sin(2.0 * kPi * f * t) * std::exp(-t * 4.2) +
                        0.42 * std::sin(2.0 * kPi * f * 2.0 * t) * std::exp(-t * 7.5) +
                        0.22 * std::sin(2.0 * kPi * f * 2.94 * t) * std::exp(-t * 18.0) +
                        0.12 * std::sin(2.0 * kPi * f * 6.25 * t) * std::exp(-t * 32.0);
    out[i] = static_cast<std::int16_t>(std::clamp(SoftLimit((body * attack + thumb) * 0.72) * 26000.0, -32767.0, 32767.0));
  }
  ApplyFadeOut(out, 441);
  return out;
}

std::vector<std::int16_t> SynthElectricEpC4() {
  const std::size_t frames = static_cast<std::size_t>(1.6 * kRate);
  std::vector<std::int16_t> out(frames, 0);
  const double f = kC4Hz;
  for (std::size_t i = 0; i < frames; ++i) {
    const double t = static_cast<double>(i) / static_cast<double>(kRate);
    const double attack = (i < 160) ? (static_cast<double>(i) / 160.0) : 1.0;
    const double trem = 0.88 + 0.12 * std::sin(2.0 * kPi * 4.8 * t);
    // Gentle FM Rhodes tine modulation
    const double mod = 0.65 * std::exp(-t * 9.0) * std::sin(2.0 * kPi * f * 7.0 * t);
    const double s = std::sin(2.0 * kPi * f * t + mod) * std::exp(-t * 2.3) +
                     0.35 * std::sin(2.0 * kPi * f * 2.0 * t) * std::exp(-t * 4.8) +
                     0.15 * std::sin(2.0 * kPi * f * 3.0 * t) * std::exp(-t * 9.5);
    out[i] = static_cast<std::int16_t>(std::clamp(SoftLimit(s * attack * trem * 0.76) * 26000.0, -32767.0, 32767.0));
  }
  ApplyFadeOut(out, 600);
  return out;
}

std::vector<std::int16_t> SynthWarmBassC4() {
  const std::size_t frames = static_cast<std::size_t>(0.95 * kRate);
  std::vector<std::int16_t> out(frames, 0);
  // C3 (130.81 Hz) warm analog LP saw + sub sine
  const double f = kC4Hz * 0.5;
  double lp = 0.0;
  for (std::size_t i = 0; i < frames; ++i) {
    const double t = static_cast<double>(i) / static_cast<double>(kRate);
    const double attack = (i < 120) ? (static_cast<double>(i) / 120.0) : 1.0;
    const double phase = std::fmod(f * t, 1.0);
    const double saw = 2.0 * phase - 1.0;
    const double cutoff = 0.04 + 0.22 * std::exp(-t * 9.0);
    lp += cutoff * (saw - lp);
    const double sub = std::sin(2.0 * kPi * f * t) * 0.55;
    const double env = std::exp(-t * 3.2);
    out[i] = static_cast<std::int16_t>(std::clamp(SoftLimit((lp + sub) * env * attack * 0.80) * 26000.0, -32767.0, 32767.0));
  }
  ApplyFadeOut(out, 441);
  return out;
}

}  // namespace

bool WriteMonoWav(const std::string& path,
                  const std::int16_t* monoSamples,
                  std::size_t frameCount,
                  std::uint32_t sampleRate) {
  std::ofstream f(path, std::ios::binary | std::ios::trunc);
  if (!f) return false;
  const std::uint32_t dataBytes = static_cast<std::uint32_t>(frameCount * 2);
  const std::uint32_t riffSize = 36 + dataBytes;
  const std::uint16_t audioFormat = 1;
  const std::uint16_t channels = 1;
  const std::uint32_t byteRate = sampleRate * 2;
  const std::uint16_t blockAlign = 2;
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
  if (dataBytes > 0 && monoSamples != nullptr) {
    f.write(reinterpret_cast<const char*>(monoSamples), static_cast<std::streamsize>(dataBytes));
  }
  return f.good();
}

int EnsureStarterSamples(const std::string& samplesDir) {
  if (samplesDir.empty()) return 0;
  std::error_code ec;
  std::filesystem::create_directories(samplesDir, ec);
  if (ec) return 0;

  struct Entry {
    const char* filename;
    std::vector<std::int16_t> (*synth)();
  };
  const Entry kPack[] = {
      {"MUSICBOX.WAV", SynthMusicBoxC4},
      {"KALIMBA.WAV", SynthKalimbaC4},
      {"ELECTRIC-EP.WAV", SynthElectricEpC4},
      {"WARM-BASS.WAV", SynthWarmBassC4},
  };

  int created = 0;
  for (const auto& item : kPack) {
    const std::string fullPath = samplesDir + "/" + item.filename;
    if (std::filesystem::exists(fullPath, ec)) continue;
    const auto pcm = item.synth();
    if (WriteMonoWav(fullPath, pcm.data(), pcm.size(), kRate)) {
      ++created;
    }
  }
  return created;
}

std::string ResolveExportDirectory(const std::string& fallbackDataDir) {
  if (access("/storage/mtp/Music", W_OK) == 0) {
    return "/storage/mtp/Music";
  }
  const std::string dir = fallbackDataDir + "/Exports";
  std::error_code ec;
  std::filesystem::create_directories(dir, ec);
  return dir;
}

std::string MakeExportWavPath(const std::string& exportDir, const std::string& prefix) {
  std::time_t now = std::time(nullptr);
  std::tm tmBuf {};
  localtime_r(&now, &tmBuf);
  char stamp[32];
  std::snprintf(stamp, sizeof(stamp), "%04d%02d%02d-%02d%02d%02d",
                tmBuf.tm_year + 1900, tmBuf.tm_mon + 1, tmBuf.tm_mday,
                tmBuf.tm_hour, tmBuf.tm_min, tmBuf.tm_sec);
  std::string base = exportDir + "/" + prefix + "-" + stamp;
  std::error_code ec;
  if (!std::filesystem::exists(base + ".wav", ec)) {
    return base + ".wav";
  }
  for (int idx = 1; idx < 100; ++idx) {
    char suffix[8];
    std::snprintf(suffix, sizeof(suffix), "-%02d", idx);
    std::string cand = base + suffix + ".wav";
    if (!std::filesystem::exists(cand, ec)) return cand;
  }
  return base + ".wav";
}

}  // namespace c1
