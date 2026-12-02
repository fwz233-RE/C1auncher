#pragma once

#include <cstddef>
#include <cstdint>
#include <string>

namespace c1 {

// Write a standard 16-bit PCM mono WAV file (for CardenzaSynth Sampler compatibility).
bool WriteMonoWav(const std::string& path,
                  const std::int16_t* monoSamples,
                  std::size_t frameCount,
                  std::uint32_t sampleRate = 44100);

// Procedurally seed a starter pack of 4 musical C4 (261.63 Hz) mono WAV instruments
// into CardenzaSynth's SharedSamplesDirectory (MUSICBOX, KALIMBA, ELECTRIC-EP, WARM-BASS)
// without overwriting any existing user files. Returns how many new files were created.
int EnsureStarterSamples(const std::string& samplesDir);

// Pick the best WAV export directory: `/storage/mtp/Music` on C1-Slim if writable,
// otherwise `<fallbackDataDir>/Exports`.
std::string ResolveExportDirectory(const std::string& fallbackDataDir);

// Generate a timestamped WAV path like `<dir>/cardenza-20261202-154800.wav`.
std::string MakeExportWavPath(const std::string& exportDir, const std::string& prefix = "cardenza");

}  // namespace c1
