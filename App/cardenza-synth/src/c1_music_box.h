#pragma once

#include <array>
#include <cstdint>
#include <vector>

namespace c1 {

struct PinNote {
  int step = 0;  // 0..15
  int row = 0;   // 0..7 (C4..C5)
};

// Interactive 4-step Music Box onboarding guide ported from https://cardenza.203.io/guide/music-box/
// and four-boxes, rendered natively onto a 296x152 32-level grayscale surface (0=white .. 31=black).
//   Step 0 (1/4): Single 3D rotating pinned cylinder + 8 bending/ringing steel comb teeth
//   Step 1 (2/4): Four miniature 3D rotating music boxes (T1 Drums, T2 Piano, T3 Chords, T4 Bass)
//                 with live Q/W/E/R per-box mute/unmute
//   Step 2 (3/4): Cylinder unrolls into 8x16 piano-roll sequencer grid with beat markers & playhead
//   Step 3 (4/4): Interactive 8x16 grid editing + live 4x4 virtual GRID key matrix on the right
class MusicBoxGuide {
public:
  static constexpr int kWidth = 296;
  static constexpr int kHeight = 152;
  static constexpr int kSteps = 16;
  static constexpr int kRows = 8;
  static constexpr int kPageCount = 4;
  static constexpr int kPresetCount = 3;

  MusicBoxGuide();

  void Reset();
  void SetActive(bool active);
  bool Active() const { return active_; }

  bool Paused() const { return paused_; }
  void TogglePaused(double nowSec);

  int PresetIndex() const { return presetIndex_; }
  const char* PresetName() const;
  void LoadPreset(int idx);
  void CyclePreset();
  void ClearPins();

  int StepIndex() const { return stepIndex_; }  // 0..3
  void SetStepIndex(int idx, double nowSec);
  void NextStep(double nowSec);
  void PrevStep(double nowSec);

  bool FourTrackDemo() const { return fourTrackDemo_; }
  void ToggleFourTrackDemo();

  // Step 1 (4 music boxes): toggle individual box T1..T4 (0..3) live!
  bool TrackBoxEnabled(int track) const;
  void ToggleTrackBox(int track);

  bool SoundEnabled() const { return soundEnabled_; }
  void SetSoundEnabled(bool on) { soundEnabled_ = on; }

  // Interactive Step 4 editing (toggle pins directly with C1-Slim keys).
  void MovePitchRow(int delta);
  void SelectPitchRow(int row, bool audition = true);
  void MoveStepCursor(int delta);
  void TogglePinAt(int step, int row, bool audition = true);
  void TogglePinAtCursor();

  int CursorStep() const { return cursorStep_; }
  int CursorRow() const { return cursorRow_; }
  const std::vector<PinNote>& Pins() const { return pins_; }

  // Advance clock and trigger audio events via c1::TriggerGuideVoice.
  bool Tick(double nowSec);

  // Render into a 296x152 32-level grayscale buffer (0 = pure white, 31 = pure black).
  void RenderGray32(std::uint8_t* gray32) const;

private:
  bool HasPin(int step, int row) const;
  void TriggerStepAudio(int step);

  bool active_ = true;
  bool paused_ = false;
  bool soundEnabled_ = true;
  bool fourTrackDemo_ = false;
  int presetIndex_ = 0;
  std::array<bool, 4> trackBoxEnabled_{{true, true, true, true}};
  int stepIndex_ = 0;        // 0: single box, 1: 4 boxes, 2: unroll grid, 3: interactive grid + 4x4 keys
  int fromStepIndex_ = 0;
  double startSec_ = 0.0;
  double pausedElapsedSec_ = 0.0;
  double stepChangedSec_ = -10.0;
  double nowSec_ = 0.0;
  int lastAudioStep_ = -1;
  int lastVisualTick_ = -1;

  int cursorStep_ = 0;
  int cursorRow_ = 0;
  std::vector<PinNote> pins_;
  std::vector<PinNote> drumPins_;
  std::vector<PinNote> chordPins_;
  std::vector<PinNote> bassPins_;
};

}  // namespace c1
