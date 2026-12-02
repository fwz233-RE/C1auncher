#include "c1_epd.h"

#include <algorithm>
#include <array>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <errno.h>
#include <fcntl.h>
#include <fstream>
#include <string>
#include <sys/file.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>
#include <vector>

namespace c1 {

namespace {

constexpr std::uint8_t kBayer4x4[16] = {
    0, 8, 2, 10,
    12, 4, 14, 6,
    3, 11, 1, 9,
    15, 7, 13, 5,
};

constexpr std::uint16_t kEpdOpStaticGray32 = 1;
constexpr std::uint16_t kEpdOpFastBW = 2;
constexpr std::uint16_t kEpdOpDynBegin = 3;
constexpr std::uint16_t kEpdOpDynFrame = 4;
constexpr std::uint16_t kEpdOpDynEnd = 5;
constexpr std::uint16_t kEpdOpPing = 6;
constexpr std::uint16_t kEpdOpHandoff = 7;

constexpr const char* kLeasePath = "/dev/shm/c1ancher-external-app.lock";
constexpr const char* kLeaseModePath = "/dev/shm/c1ancher-external-app.mode";
constexpr const char* kEpaperDev = "/dev/epaper_lcd";
constexpr const char* kEpaperRefresh = "/sys/devices/platform/e0266a128/epaper/refresh";
constexpr const char* kEpaperFastOnly = "/sys/devices/platform/e0266a128/epaper/fast_refresh_only";

bool WriteAll(int fd, const std::uint8_t* data, std::size_t len) {
  std::size_t off = 0;
  while (off < len) {
    const ssize_t n = write(fd, data + off, len - off);
    if (n > 0) {
      off += static_cast<std::size_t>(n);
    } else if (n < 0 && errno == EINTR) {
      continue;
    } else {
      return false;
    }
  }
  return true;
}

bool ReadAll(int fd, std::uint8_t* data, std::size_t len) {
  std::size_t off = 0;
  while (off < len) {
    const ssize_t n = read(fd, data + off, len - off);
    if (n > 0) {
      off += static_cast<std::size_t>(n);
    } else if (n < 0 && errno == EINTR) {
      continue;
    } else {
      return false;
    }
  }
  return true;
}

bool WriteSysfsDigit(const char* path, char digit) {
  const int fd = open(path, O_WRONLY | O_CLOEXEC);
  if (fd < 0) return false;
  const ssize_t n = write(fd, &digit, 1);
  close(fd);
  return n == 1;
}

std::string ResolveEpdBinary() {
  if (const char* env = std::getenv("C1_EPD_BIN"); env != nullptr && env[0] != '\0') {
    return env;
  }
  return "/usr/data/c1/bin/C1ancher";
}

std::string ResolveResponseTable() {
  if (const char* env = std::getenv("C1_EPD_RESPONSE_TABLE"); env != nullptr && env[0] != '\0') {
    return env;
  }
  const char* candidates[] = {
      "assets/pixel_response.bin",
      "/storage/c1/share/c1epd/pixel_response.bin",
  };
  for (const char* p : candidates) {
    struct stat st {};
    if (stat(p, &st) == 0 && S_ISREG(st.st_mode)) return p;
  }
  return {};
}

// Minimal CRC32 + Adler32 for dependency-free uncompressed PNG output.
std::uint32_t Crc32(const std::uint8_t* data, std::size_t len) {
  std::uint32_t crc = 0xffffffffu;
  for (std::size_t i = 0; i < len; ++i) {
    crc ^= data[i];
    for (int b = 0; b < 8; ++b) {
      crc = (crc & 1u) ? (0xedb88320u ^ (crc >> 1)) : (crc >> 1);
    }
  }
  return crc ^ 0xffffffffu;
}

std::uint32_t Adler32(const std::uint8_t* data, std::size_t len) {
  std::uint32_t s1 = 1, s2 = 0;
  for (std::size_t i = 0; i < len; ++i) {
    s1 = (s1 + data[i]) % 65521u;
    s2 = (s2 + s1) % 65521u;
  }
  return (s2 << 16) | s1;
}

void AppendBE32(std::vector<std::uint8_t>& out, std::uint32_t v) {
  out.push_back(static_cast<std::uint8_t>((v >> 24) & 0xffu));
  out.push_back(static_cast<std::uint8_t>((v >> 16) & 0xffu));
  out.push_back(static_cast<std::uint8_t>((v >> 8) & 0xffu));
  out.push_back(static_cast<std::uint8_t>(v & 0xffu));
}

void AppendChunk(std::vector<std::uint8_t>& png, const char type[4], const std::vector<std::uint8_t>& data) {
  AppendBE32(png, static_cast<std::uint32_t>(data.size()));
  const std::size_t start = png.size();
  png.insert(png.end(), type, type + 4);
  png.insert(png.end(), data.begin(), data.end());
  AppendBE32(png, Crc32(png.data() + start, png.size() - start));
}

}  // namespace

void ConvertGray32ToBw(const std::uint8_t* gray32, std::uint8_t* bwOut) {
  std::memset(bwOut, 0, kBwFrameBytes);
  for (int y = 0; y < kDisplayHeight; ++y) {
    const int stripBase = (y / 8) * kDisplayWidth;
    const std::uint8_t bit = static_cast<std::uint8_t>(0x80u >> (y & 7));
    const std::uint8_t* row = gray32 + y * kDisplayWidth;
    const int bayerRow = (y & 3) << 2;
    for (int x = 0; x < kDisplayWidth; ++x) {
      const int rank = std::min<int>(31, row[x]);  // 0=white, 31=black
      // Threshold via 4x4 Bayer matrix scaled to 0..31 (0 always white, 31 always black).
      const int thresh = static_cast<int>(kBayer4x4[bayerRow | (x & 3)]) * 2 + 1;
      if (rank >= thresh) {
        bwOut[stripBase + x] |= bit;
      }
    }
  }
}

bool WriteGray32Png(const std::string& path, const std::uint8_t* gray32) {
  // Raw PNG scanlines: 1 filter byte (0) + 296 gray bytes per row (255=white, 0=black).
  std::vector<std::uint8_t> raw;
  raw.reserve(static_cast<std::size_t>(kDisplayHeight) * (kDisplayWidth + 1));
  for (int y = 0; y < kDisplayHeight; ++y) {
    raw.push_back(0);
    for (int x = 0; x < kDisplayWidth; ++x) {
      const int rank = std::min<int>(31, gray32[y * kDisplayWidth + x]);
      raw.push_back(static_cast<std::uint8_t>(255 - (rank * 255) / 31));
    }
  }

  // Zlib stream with stored (uncompressed) deflate blocks.
  std::vector<std::uint8_t> z;
  z.push_back(0x78);
  z.push_back(0x01);
  std::size_t off = 0;
  while (off < raw.size()) {
    const std::size_t chunk = std::min<std::size_t>(65535u, raw.size() - off);
    const bool finalBlock = (off + chunk == raw.size());
    z.push_back(finalBlock ? 0x01 : 0x00);
    const std::uint16_t len = static_cast<std::uint16_t>(chunk);
    const std::uint16_t nlen = static_cast<std::uint16_t>(~len);
    z.push_back(static_cast<std::uint8_t>(len & 0xffu));
    z.push_back(static_cast<std::uint8_t>((len >> 8) & 0xffu));
    z.push_back(static_cast<std::uint8_t>(nlen & 0xffu));
    z.push_back(static_cast<std::uint8_t>((nlen >> 8) & 0xffu));
    z.insert(z.end(), raw.begin() + static_cast<std::ptrdiff_t>(off),
             raw.begin() + static_cast<std::ptrdiff_t>(off + chunk));
    off += chunk;
  }
  AppendBE32(z, Adler32(raw.data(), raw.size()));

  std::vector<std::uint8_t> png = {0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'};
  std::vector<std::uint8_t> ihdr;
  AppendBE32(ihdr, kDisplayWidth);
  AppendBE32(ihdr, kDisplayHeight);
  ihdr.push_back(8);  // 8-bit
  ihdr.push_back(0);  // grayscale
  ihdr.push_back(0);
  ihdr.push_back(0);
  ihdr.push_back(0);
  AppendChunk(png, "IHDR", ihdr);
  AppendChunk(png, "IDAT", z);
  AppendChunk(png, "IEND", {});

  std::ofstream out(path, std::ios::binary | std::ios::trunc);
  if (!out) return false;
  out.write(reinterpret_cast<const char*>(png.data()), static_cast<std::streamsize>(png.size()));
  return out.good();
}

EpdDisplay::~EpdDisplay() {
  Close();
}

bool EpdDisplay::AcquireLease() {
  if (const char* rawFd = std::getenv("C1_APP_LEASE_FD"); rawFd != nullptr && rawFd[0] != '\0') {
    const int inherited = std::atoi(rawFd);
    if (inherited >= 0) {
      leaseFd_ = inherited;
      leaseOwned_ = false;
      return true;
    }
  }

  // Standalone launch: acquire C1ancher external-app lease if /dev/shm exists.
  const int fd = open(kLeasePath, O_CREAT | O_RDWR | O_NOFOLLOW | O_CLOEXEC, 0600);
  if (fd < 0) return true;  // Non-C1 environment
  if (flock(fd, LOCK_EX | LOCK_NB) != 0) {
    close(fd);
    return false;
  }
  leaseFd_ = fd;
  leaseOwned_ = true;

  const int mfd = open(kLeaseModePath, O_CREAT | O_WRONLY | O_TRUNC | O_CLOEXEC, 0600);
  if (mfd >= 0) {
    const char modeStr[] = "direct";
    const ssize_t ignored = write(mfd, modeStr, sizeof(modeStr) - 1);
    (void)ignored;
    close(mfd);
  }
  return true;
}

void EpdDisplay::ReleaseLease() {
  if (leaseOwned_ && leaseFd_ >= 0) {
    close(leaseFd_);
  }
  leaseFd_ = -1;
  leaseOwned_ = false;
}

bool EpdDisplay::ProbeEpdSession(const std::string& binPath) const {
  if (access(binPath.c_str(), X_OK) != 0) return false;
  int outPipe[2] = {-1, -1};
  if (pipe(outPipe) != 0) return false;
  const pid_t pid = fork();
  if (pid < 0) {
    close(outPipe[0]);
    close(outPipe[1]);
    return false;
  }
  if (pid == 0) {
    close(outPipe[0]);
    dup2(outPipe[1], STDOUT_FILENO);
    close(outPipe[1]);
    int devnull = open("/dev/null", O_RDWR);
    if (devnull >= 0) {
      dup2(devnull, STDIN_FILENO);
      dup2(devnull, STDERR_FILENO);
      close(devnull);
    }
    execl(binPath.c_str(), binPath.c_str(), "epd", "probe", static_cast<char*>(nullptr));
    _exit(127);
  }
  close(outPipe[1]);
  char buf[128] = {};
  const ssize_t n = read(outPipe[0], buf, sizeof(buf) - 1);
  close(outPipe[0]);
  int status = 0;
  if (waitpid(pid, &status, 0) != pid) return false;
  if (!WIFEXITED(status) || WEXITSTATUS(status) != 0 || n <= 0) return false;
  return std::strstr(buf, "C1EPD-PROBE") != nullptr && std::strstr(buf, "supported=1") != nullptr;
}

bool EpdDisplay::OpenSession(const std::string& binPath, const std::string& responseTablePath) {
  int inPipe[2] = {-1, -1};
  int outPipe[2] = {-1, -1};
  if (pipe(inPipe) != 0) return false;
  if (pipe(outPipe) != 0) {
    close(inPipe[0]);
    close(inPipe[1]);
    return false;
  }

  int dupLease = (leaseFd_ >= 0) ? dup(leaseFd_) : -1;

  const pid_t pid = fork();
  if (pid < 0) {
    close(inPipe[0]);
    close(inPipe[1]);
    close(outPipe[0]);
    close(outPipe[1]);
    if (dupLease >= 0) close(dupLease);
    return false;
  }
  if (pid == 0) {
    dup2(inPipe[0], STDIN_FILENO);
    dup2(outPipe[1], STDOUT_FILENO);
    int devnull = open("/dev/null", O_WRONLY);
    if (devnull >= 0) {
      dup2(devnull, STDERR_FILENO);
      close(devnull);
    }
    if (dupLease >= 0) {
      if (dupLease != 3) {
        dup2(dupLease, 3);
        close(dupLease);
      }
      int fl = fcntl(3, F_GETFD);
      if (fl >= 0) fcntl(3, F_SETFD, fl & ~FD_CLOEXEC);
    }
    close(inPipe[0]);
    close(inPipe[1]);
    close(outPipe[0]);
    close(outPipe[1]);

    std::vector<const char*> argv;
    argv.push_back(binPath.c_str());
    argv.push_back("epd");
    argv.push_back("session");
    if (!responseTablePath.empty()) {
      argv.push_back("--response-table");
      argv.push_back(responseTablePath.c_str());
    }
    if (dupLease >= 0) {
      argv.push_back("--lease-fd");
      argv.push_back("3");
    }
    argv.push_back(nullptr);
    execv(binPath.c_str(), const_cast<char* const*>(argv.data()));
    _exit(127);
  }

  close(inPipe[0]);
  close(outPipe[1]);
  if (dupLease >= 0) close(dupLease);

  sessionPid_ = pid;
  sessionStdin_ = inPipe[1];
  sessionStdout_ = outPipe[0];
  (void)fcntl(sessionStdin_, F_SETFD, FD_CLOEXEC);
  (void)fcntl(sessionStdout_, F_SETFD, FD_CLOEXEC);

  if (!SessionRoundTrip(kEpdOpPing, 0, 0, nullptr, 0)) {
    Close();
    return false;
  }
  return true;
}

bool EpdDisplay::SessionRoundTrip(std::uint16_t op, std::uint16_t flags, std::uint32_t arg0,
                                  const std::uint8_t* payload, std::size_t payloadLen) {
  if (sessionStdin_ < 0 || sessionStdout_ < 0) return false;
  std::uint8_t hdr[16];
  std::memcpy(hdr, "C1E1", 4);
  hdr[4] = static_cast<std::uint8_t>(op & 0xffu);
  hdr[5] = static_cast<std::uint8_t>((op >> 8) & 0xffu);
  hdr[6] = static_cast<std::uint8_t>(flags & 0xffu);
  hdr[7] = static_cast<std::uint8_t>((flags >> 8) & 0xffu);
  hdr[8] = static_cast<std::uint8_t>(arg0 & 0xffu);
  hdr[9] = static_cast<std::uint8_t>((arg0 >> 8) & 0xffu);
  hdr[10] = static_cast<std::uint8_t>((arg0 >> 16) & 0xffu);
  hdr[11] = static_cast<std::uint8_t>((arg0 >> 24) & 0xffu);
  const std::uint32_t plen = static_cast<std::uint32_t>(payloadLen);
  hdr[12] = static_cast<std::uint8_t>(plen & 0xffu);
  hdr[13] = static_cast<std::uint8_t>((plen >> 8) & 0xffu);
  hdr[14] = static_cast<std::uint8_t>((plen >> 16) & 0xffu);
  hdr[15] = static_cast<std::uint8_t>((plen >> 24) & 0xffu);

  if (!WriteAll(sessionStdin_, hdr, sizeof(hdr))) return false;
  if (payloadLen > 0 && payload != nullptr) {
    if (!WriteAll(sessionStdin_, payload, payloadLen)) return false;
  }
  std::uint8_t rep[8];
  if (!ReadAll(sessionStdout_, rep, sizeof(rep))) return false;
  if (std::memcmp(rep, "C1R1", 4) != 0) return false;
  const std::int32_t status = static_cast<std::int32_t>(
      static_cast<std::uint32_t>(rep[4]) |
      (static_cast<std::uint32_t>(rep[5]) << 8) |
      (static_cast<std::uint32_t>(rep[6]) << 16) |
      (static_cast<std::uint32_t>(rep[7]) << 24));
  return status == 0;
}

void EpdDisplay::EndDynamicIfActive() {
  if (dynamicActive_ && sessionPid_ > 0) {
    (void)SessionRoundTrip(kEpdOpDynEnd, 0, 0, nullptr, 0);
    dynamicActive_ = false;
  }
}

bool EpdDisplay::Open(EpdMode mode) {
  Close();
  mode_ = mode;
  if (!AcquireLease()) return false;

  const std::string epdBin = ResolveEpdBinary();
  const std::string respTable = ResolveResponseTable();
  hasResponseTable_ = !respTable.empty();

  if (ProbeEpdSession(epdBin)) {
    if (OpenSession(epdBin, respTable)) {
      open_ = true;
      return true;
    }
  }

  // Fallback to standard kernel /dev/epaper_lcd (works on current C1-Slim & QEMU simulator).
  // Match C1ancher's hal/linux/display.c: verify device access and open/write/close per frame.
  if (access(kEpaperDev, W_OK) == 0) {
    hasEpaperDev_ = true;
    open_ = true;
    usleep(150000);  // Let launcher observe lease before first full frame.
    return true;
  }

  ReleaseLease();
  return false;
}

void EpdDisplay::Close() {
  if (sessionPid_ > 0) {
    EndDynamicIfActive();
    (void)SessionRoundTrip(kEpdOpHandoff, 0, 0, nullptr, 0);
    if (sessionStdin_ >= 0) {
      close(sessionStdin_);
      sessionStdin_ = -1;
    }
    if (sessionStdout_ >= 0) {
      close(sessionStdout_);
      sessionStdout_ = -1;
    }
    int status = 0;
    for (int i = 0; i < 30; ++i) {
      if (waitpid(sessionPid_, &status, WNOHANG) == sessionPid_) {
        sessionPid_ = -1;
        break;
      }
      usleep(10000);
    }
    if (sessionPid_ > 0) {
      kill(sessionPid_, SIGTERM);
      (void)waitpid(sessionPid_, &status, 0);
      sessionPid_ = -1;
    }
  }
  if (hasEpaperDev_) {
    (void)WriteSysfsDigit(kEpaperFastOnly, '0');
    hasEpaperDev_ = false;
  }
  ReleaseLease();
  open_ = false;
  hasLastBw_ = false;
  hasLastGray_ = false;
}

void EpdDisplay::CycleMode() {
  if (!UsingSession()) {
    mode_ = EpdMode::FastBW;
    return;
  }
  EndDynamicIfActive();
  switch (mode_) {
    case EpdMode::Auto:
      mode_ = EpdMode::FastBW;
      break;
    case EpdMode::FastBW:
      mode_ = EpdMode::Gray32;
      break;
    case EpdMode::Gray32:
      mode_ = hasResponseTable_ ? EpdMode::Dynamic : EpdMode::Auto;
      break;
    case EpdMode::Dynamic:
      mode_ = EpdMode::Auto;
      break;
  }
  hasLastBw_ = false;
  hasLastGray_ = false;
}

const char* EpdDisplay::ModeLabel() const {
  if (!UsingSession()) return "BW";
  switch (mode_) {
    case EpdMode::Auto:
      return "AUTO";
    case EpdMode::FastBW:
      return "BW";
    case EpdMode::Gray32:
      return "G32";
    case EpdMode::Dynamic:
      return "DYN";
  }
  return "BW";
}

bool EpdDisplay::Present(const std::uint8_t* gray32, bool preferGray32, bool forceFull) {
  if (!open_ || gray32 == nullptr) return false;

  if (sessionPid_ > 0) {
    if (mode_ == EpdMode::Dynamic && hasResponseTable_) {
      if (!dynamicActive_) {
        if (!SessionRoundTrip(kEpdOpDynBegin, 1, 0, nullptr, 0)) {
          mode_ = EpdMode::FastBW;
        } else {
          dynamicActive_ = true;
        }
      }
      if (dynamicActive_) {
        if (!forceFull && hasLastGray_ && std::memcmp(gray32, lastGray_.data(), kGray32Bytes) == 0) {
          return true;
        }
        if (SessionRoundTrip(kEpdOpDynFrame, 0, 0u, gray32, kGray32Bytes)) {
          std::memcpy(lastGray_.data(), gray32, kGray32Bytes);
          hasLastGray_ = true;
          return true;
        }
        EndDynamicIfActive();
      }
    }

    const bool useStaticGray = (mode_ == EpdMode::Gray32) || (mode_ == EpdMode::Auto && preferGray32);
    if (useStaticGray) {
      EndDynamicIfActive();
      if (!forceFull && hasLastGray_ && std::memcmp(gray32, lastGray_.data(), kGray32Bytes) == 0) {
        return true;
      }
      const std::uint16_t clearFlags = forceFull ? 0 : 1;  // 0=native, 1=fast white
      if (SessionRoundTrip(kEpdOpStaticGray32, clearFlags, 0, gray32, kGray32Bytes)) {
        std::memcpy(lastGray_.data(), gray32, kGray32Bytes);
        hasLastGray_ = true;
        hasLastBw_ = false;
        return true;
      }
    }

    EndDynamicIfActive();
    std::array<std::uint8_t, kBwFrameBytes> bw{};
    ConvertGray32ToBw(gray32, bw.data());
    if (!forceFull && hasLastBw_ && bw == lastBw_) return true;
    const std::uint16_t flags = (!hasLastBw_ || forceFull) ? 1 : 0;
    if (SessionRoundTrip(kEpdOpFastBW, flags, 0, bw.data(), bw.size())) {
      lastBw_ = bw;
      hasLastBw_ = true;
      return true;
    }
    return false;
  }

  // Kernel /dev/epaper_lcd path (mirrors C1ancher/src/hal/linux/display.c exactly):
  // Never overwrite fast_refresh_only='1' right after a full refresh write(), because
  // lcd_disp_wq executes asynchronously and needs fast_refresh_only='0' to run
  // e0266a128_lcd_init + full waveform! With fast_refresh_only='0', the kernel driver
  // automatically performs fast refreshes for subsequent frames (up to refresh_max=30).
  if (!hasEpaperDev_) return false;
  std::array<std::uint8_t, kBwFrameBytes> bw{};
  ConvertGray32ToBw(gray32, bw.data());
  if (!forceFull && hasLastBw_ && bw == lastBw_) return true;

  const bool doFull = forceFull || !hasLastBw_;
  if (doFull) {
    (void)WriteSysfsDigit(kEpaperFastOnly, '0');
    (void)WriteSysfsDigit(kEpaperRefresh, '1');
  }

  const int fd = open(kEpaperDev, O_WRONLY | O_NONBLOCK | O_CLOEXEC);
  if (fd < 0) return false;
  const ssize_t n = write(fd, bw.data(), bw.size());
  const int closeRc = close(fd);
  if (n != static_cast<ssize_t>(bw.size()) || closeRc != 0) return false;

  lastBw_ = bw;
  hasLastBw_ = true;
  return true;
}

}  // namespace c1
