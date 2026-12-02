#pragma once

#include <map>
#include <string>

namespace c1 {

// Persistent UTF-8 Chinese display label registry stored alongside Cardenza projects
// (<storageRoot>/c1_labels.tsv) so .ccproj filenames stay 100% ASCII compatible
// while showing rich Chinese titles in the C1-Slim UI.
class LabelStore {
public:
  bool Load(const std::string& path);
  bool Save(const std::string& path) const;

  void Set(const std::string& asciiKey, const std::string& utf8Label);
  std::string Get(const std::string& asciiKey) const;

  // Turn arbitrary UTF-8 input (ASCII or Chinese) into a valid Cardenza ASCII project slug
  // (uppercase A-Z, 0-9, space, '-') up to maxLen bytes.
  static std::string MakeAsciiSlug(const std::string& utf8Input, std::size_t maxLen = 16);

private:
  std::map<std::string, std::string> labels_;
};

}  // namespace c1
