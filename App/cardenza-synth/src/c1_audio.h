#pragma once

#include <cstddef>
#include <cstdint>
#include <string>

namespace c1 {

enum class GuideVoiceKind : std::uint8_t {
  Bell = 0,
  Piano = 1,
  Chord = 2,
  Bass = 3,
  Kick = 4,
  Snare = 5,
  Hat = 6,
};

struct AudioConfig {
  bool enableOutput = true;          // false for headless/host tests
  std::uint32_t outputRate = 48000;  // 48000 Hz works across ES8326 & QEMU AC97
  std::string aplayPath = "/usr/bin/aplay";
  std::string arecordPath = "/usr/bin/arecord";
  std::string alsaDevice = "hw:0,0";
};

// Configure and start/stop the low-latency audio output thread.
void ConfigureAudio(const AudioConfig& config);
bool StartAudioOutput();
void StopAudioOutput();
bool IsAudioOutputRunning();

// Mute/unmute the CardenzaSynth core mix while the Music Box interactive guide plays.
void SetSynthMixMuted(bool muted);

// Trigger an instant synthesized sound for the interactive Music Box guide (lock-free).
void TriggerGuideVoice(GuideVoiceKind kind, int midiNote, float velocity = 1.0f);
void SilenceGuideVoices();

// Offline stereo 44.1 kHz render helper for host unit tests and --demo-wav export.
void RenderMixedAudio44k(std::int16_t* stereoOut, std::size_t frameCount);

// Write a 16-bit stereo WAV file from rendered audio.
bool WriteStereoWav(const std::string& path, const std::int16_t* stereoSamples,
                    std::size_t frameCount, std::uint32_t sampleRate);

}  // namespace c1
