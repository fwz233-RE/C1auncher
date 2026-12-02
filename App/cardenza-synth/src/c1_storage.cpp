#include "c1_device.h"

#include "Devices/Cardenza/CardenzaHAL/storage/app_dir_logic.h"
#include "Devices/Device.h"

#include <atomic>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <mutex>
#include <string>
#include <sys/stat.h>
#include <system_error>
#include <unistd.h>
#include <vector>

namespace {

namespace fs = std::filesystem;

std::mutex g_storageMutex;
std::string g_storageRoot;
std::atomic<bool> g_storageMounted{true};

bool CheckStorageMountSafe(const fs::path& path) {
  // For /storage/* paths on C1-Slim, ensure /storage is an independent mount
  // (different device ID from '/') and not a symlink, matching c1device policy.
  const std::string generic = path.generic_string();
  if (generic == "/storage" || generic.rfind("/storage/", 0) == 0) {
    struct stat rootSt {};
    struct stat storSt {};
    if (lstat("/", &rootSt) != 0 || lstat("/storage", &storSt) != 0) {
      return false;
    }
    if (!S_ISDIR(storSt.st_mode) || storSt.st_dev == rootSt.st_dev) {
      // Allow fallback if running inside QEMU simulator where /storage may share dev
      // only if explicitly writable; check access(W_OK).
      if (access("/storage", W_OK) != 0) {
        return false;
      }
    }
  }
  return true;
}

fs::path ResolveRootLocked() {
  if (!g_storageRoot.empty()) {
    return fs::path(g_storageRoot);
  }
  if (const char* env = std::getenv("CARDENZA_DATA_DIR"); env != nullptr && env[0] != '\0') {
    g_storageRoot = env;
    return fs::path(g_storageRoot);
  }
  // On C1-Slim device, use /storage/c1/cardenza if /storage is writable;
  // otherwise fall back to ./sdcard for desktop/host testing.
  if (CheckStorageMountSafe("/storage/c1/cardenza")) {
    struct stat st {};
    if (stat("/storage", &st) == 0 && S_ISDIR(st.st_mode) && access("/storage", W_OK) == 0) {
      g_storageRoot = "/storage/c1/cardenza";
      return fs::path(g_storageRoot);
    }
  }
  std::error_code ec;
  fs::path cwd = fs::current_path(ec);
  fs::path fallback = (ec ? fs::path(".") : cwd) / "sdcard";
  g_storageRoot = fallback.generic_string();
  return fallback;
}

}  // namespace

namespace c1 {

void SetStorageRoot(const std::string& rootPath) {
  std::lock_guard<std::mutex> lock(g_storageMutex);
  g_storageRoot = rootPath;
}

std::string GetStorageRoot() {
  std::lock_guard<std::mutex> lock(g_storageMutex);
  return ResolveRootLocked().generic_string();
}

void SetStorageMounted(bool mounted) {
  g_storageMounted.store(mounted);
}

}  // namespace c1

namespace Device::Storage {

std::string RootPath() {
  std::lock_guard<std::mutex> lock(g_storageMutex);
  return ResolveRootLocked().generic_string();
}

std::string AppPath() {
  std::lock_guard<std::mutex> lock(g_storageMutex);
  return (ResolveRootLocked() / "Apps" / "CardenzaSynth").generic_string();
}

bool MoveIntoAppPath(const std::string& oldPath) {
  if (!IsMounted()) return false;
  struct PosixFileSystem final : CardenzaHAL::Storage::AppDirLogic::FileSystem {
    Kind Stat(const std::string& path) override {
      std::error_code ec;
      const fs::file_status st = fs::status(path, ec);
      if (ec || !fs::exists(st)) return Kind::None;
      return fs::is_directory(st) ? Kind::Directory : Kind::File;
    }
    bool List(const std::string& path, std::vector<std::string>& names) override {
      std::error_code ec;
      for (fs::directory_iterator it(path, ec), end; !ec && it != end; it.increment(ec)) {
        names.push_back(it->path().filename().generic_string());
      }
      return !ec;
    }
    bool Rename(const std::string& from, const std::string& to) override {
      std::error_code ec;
      if (fs::exists(to, ec)) return false;
      fs::rename(from, to, ec);
      return !ec;
    }
    bool MakeDirectory(const std::string& path) override {
      std::error_code ec;
      return fs::create_directory(path, ec) && !ec;
    }
    bool RemoveDirectory(const std::string& path) override {
      std::error_code ec;
      return fs::is_empty(path, ec) && !ec && fs::remove(path, ec) && !ec;
    }
  } card;
  const std::string to = AppPath();
  const auto report = CardenzaHAL::Storage::AppDirLogic::Migrate(card, RootPath(), oldPath, to);
  return report.outcome != CardenzaHAL::Storage::MigrateReport::Outcome::Failed;
}

bool Mount() {
  if (!g_storageMounted.load()) return false;
  fs::path root;
  {
    std::lock_guard<std::mutex> lock(g_storageMutex);
    root = ResolveRootLocked();
  }
  if (!CheckStorageMountSafe(root)) return false;
  std::error_code ec;
  fs::create_directories(root, ec);
  return fs::is_directory(root, ec);
}

void CheckAfterIoError() {}

bool IsMounted() {
  if (!g_storageMounted.load()) return false;
  fs::path root;
  {
    std::lock_guard<std::mutex> lock(g_storageMutex);
    root = ResolveRootLocked();
  }
  std::error_code ec;
  return fs::is_directory(root, ec);
}

std::uint64_t CapacityBytes() {
  if (!IsMounted()) return 0;
  std::error_code ec;
  const fs::space_info info = fs::space(RootPath(), ec);
  return ec ? 0 : static_cast<std::uint64_t>(info.capacity);
}

std::uint64_t FreeBytes() {
  if (!IsMounted()) return 0;
  std::error_code ec;
  const fs::space_info info = fs::space(RootPath(), ec);
  return ec ? 0 : static_cast<std::uint64_t>(info.available);
}

}  // namespace Device::Storage
