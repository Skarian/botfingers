#pragma once
// Who may keep one of the board's two Bluetooth connections, and what the board shows itself as while one is free.
//
// It shows itself as one of two devices at a time: a touch screen for an iPad, or the service for a computer. A link
// keeps its slot by doing a job: an iPad that takes the reports, a computer that is paired here. Any other is dropped
// after a while: a stranger's, or that of a Mac that paired with the board as a keyboard and never types on it.

enum Face { FACE_NONE, FACE_IPAD, FACE_COMPUTER };

struct Peer {
  bool up;        // someone holds this slot
  bool computer;  // through the face for computers
  bool job;
  bool fresh;     // still within its grace
};

inline bool slot_idle(const Peer &p) { return p.up && !p.job && !p.fresh; }

// With one side here, the board shows itself to the other; with none, they take turns.
inline Face wanted_face(const Peer *p, int n, bool computersTurn) {
  int up = 0;
  bool ipad = false, computer = false;
  for (int i = 0; i < n; i++) {
    if (!p[i].up) continue;
    up++;
    if (p[i].computer) computer = true;
    else if (p[i].job) ipad = true;  // an idle one on this side must not hide the other
  }
  if (up >= n || (ipad && computer)) return FACE_NONE;
  if (ipad) return FACE_COMPUTER;
  if (computer) return FACE_IPAD;
  return computersTurn ? FACE_COMPUTER : FACE_IPAD;
}
