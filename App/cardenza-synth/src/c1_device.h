#pragma once

#include <cstddef>
#include <cstdint>
#include <string>

#include "Devices/Device.h"

namespace c1 {

// Device bridge API used by the C1-Slim runtime to drive Cardenza's Device facade.
void SetMatrixKey(std::size_t row, std::size_t column, bool pressed);
void ClearMatrixKeys();
void SetHomeButton(bool pressed);
void SetStorageRoot(const std::string& rootPath);
std::string GetStorageRoot();
void SetStorageMounted(bool mounted);

// Monotonic display frame revision incremented on Device::Display::Present().
std::uint32_t DisplayRevision();
// Monotonic LED frame revision incremented on Device::LED::Present().
std::uint32_t LedRevision();

}  // namespace c1
