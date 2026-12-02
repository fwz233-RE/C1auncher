#include "c1_labels.h"

#include <cctype>
#include <cstdio>
#include <fstream>
#include <sstream>

namespace c1 {

bool LabelStore::Load(const std::string& path) {
  labels_.clear();
  std::ifstream in(path);
  if (!in) return false;
  std::string line;
  while (std::getline(in, line)) {
    const auto tab = line.find('\t');
    if (tab == std::string::npos || tab == 0) continue;
    std::string key = line.substr(0, tab);
    std::string val = line.substr(tab + 1);
    while (!val.empty() && (val.back() == '\r' || val.back() == '\n')) val.pop_back();
    if (!val.empty()) labels_[key] = val;
  }
  return true;
}

bool LabelStore::Save(const std::string& path) const {
  const std::string tmp = path + ".tmp";
  {
    std::ofstream out(tmp, std::ios::trunc);
    if (!out) return false;
    for (const auto& [k, v] : labels_) {
      out << k << '\t' << v << '\n';
    }
    out.flush();
    if (!out.good()) return false;
  }
  return std::rename(tmp.c_str(), path.c_str()) == 0;
}

void LabelStore::Set(const std::string& asciiKey, const std::string& utf8Label) {
  if (asciiKey.empty()) return;
  if (utf8Label.empty()) {
    labels_.erase(asciiKey);
  } else {
    labels_[asciiKey] = utf8Label;
  }
}

std::string LabelStore::Get(const std::string& asciiKey) const {
  const auto it = labels_.find(asciiKey);
  return it == labels_.end() ? std::string{} : it->second;
}

std::string LabelStore::MakeAsciiSlug(const std::string& utf8Input, std::size_t maxLen) {
  std::string ascii;
  bool hasNonAscii = false;
  std::uint32_t fnv = 2166136261u;
  for (unsigned char c : utf8Input) {
    fnv ^= c;
    fnv *= 16777619u;
    if (c >= 0x80u) {
      hasNonAscii = true;
      continue;
    }
    const char up = static_cast<char>(std::toupper(c));
    if ((up >= 'A' && up <= 'Z') || (up >= '0' && up <= '9') || up == ' ' || up == '-') {
      ascii.push_back(up);
    }
  }
  // Trim leading/trailing spaces
  while (!ascii.empty() && ascii.front() == ' ') ascii.erase(ascii.begin());
  while (!ascii.empty() && ascii.back() == ' ') ascii.pop_back();

  if (!hasNonAscii && !ascii.empty()) {
    if (ascii.size() > maxLen) ascii.resize(maxLen);
    return ascii;
  }
  // Deterministic readable ASCII slug for Chinese names so .ccproj stays protocol-valid.
  char hex[16];
  std::snprintf(hex, sizeof(hex), "CN-%06X", fnv & 0xFFFFFFu);
  if (ascii.empty()) return std::string(hex).substr(0, maxLen);
  std::string combined = ascii.substr(0, maxLen > 7 ? maxLen - 7 : 0);
  if (!combined.empty()) combined.push_back('-');
  combined += (hex + 3);
  if (combined.size() > maxLen) combined.resize(maxLen);
  return combined;
}

}  // namespace c1
