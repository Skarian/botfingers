#pragma once
#include <atomic>
#include <cstdint>

// Which connected iPad gets the reports. A session is its connection plus one (0: none) in the low 16 bits, and a count
// above them that goes up when it leaves: a command that waited for an iPad that has gone is not done on the next one,
// even on the same connection number.
class IpadTarget {
  std::atomic<uint32_t> state{0};

public:
  uint32_t session() const { return state.load(); }
  static int conn(uint32_t session) { return int(session & 0xffff) - 1; }

  bool claim(uint16_t c) {
    auto old = session();
    return conn(old) < 0 && state.compare_exchange_strong(old, old | (uint32_t(c) + 1));
  }
  void leave(uint16_t c) {
    auto old = session();
    if (conn(old) == c) state.compare_exchange_strong(old, (old & 0xffff0000u) + 0x10000u);
  }
};
