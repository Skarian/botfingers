# The link between the PC and the board

Bluetooth LE. The PC sends commands as lines of text, the board answers each and sends its status once a second. The PC
does not pair with the board through the operating system: the link is authenticated and encrypted here instead, so no
stale pairing can break it. The PC's side is `internal/board`, the board's is `firmware/link.cpp` and
`firmware/session.cpp`.

## Finding the board

The board shows itself as one of two devices at a time, both named `botfingers XXXX` (the end of its Bluetooth address):

| | for an iPad | for a computer |
|---|---|---|
| address | the board's own for device 0; random static ones, made from it, for the others | another random static one |
| services shown | `0000` (a marker, there is no such service), HID, battery | `0010` |

With an iPad connected it shows the computer's side, with a computer the iPad's, with neither they take turns. If a
computer sees only `0000`, another computer holds the board. On the computer's side the board hides its HID service.

Up to 8 devices (iPads, phones) can pair, each with an address of its own. The board shows only the address of the one it
is told to (`device N`), so the others can't connect. It keeps the choice when it loses power.

Every UUID here is `6e400001-a9e8-4b1b-9c39-6d6f8a3c` and the four digits. Service `0010` has:

| characteristic | |
|---|---|
| `0011` write | frames from the PC that do not fit one packet |
| `0013` write without response | the others |
| `0012` notify | frames from the board |

One write at a time, so that frames arrive in order. A link that starts no session within 15 s is dropped.

## Frames

One byte for the type, then the body. A notification holds at most MTU - 3 bytes.

| type | from | body |
|---|---|---|
| `01` PAIR | PC | `c_pub[32] client_id[16]` |
| `81` PAIRED | board | `b_pub[32] board_id[6] mac[16]` |
| `02` HELLO | PC | `client_id[16] c_nonce[16]` |
| `82` WELCOME | board | `b_nonce[16] board_id[6] mac[16]` |
| `10` DATA | both | `ctr[4, little-endian] ciphertext tag[12]` |
| `E0` ERROR | board | the reason, as plain text |

`client_id` is random, made once on each PC. `board_id` is the board's Bluetooth address. The board keeps the keys of four
computers; a fifth replaces the oldest.

### Pairing

Only within 3 minutes after the board got power. Like Bluetooth's Just Works, this is safe against everyone who is not
near during that time.

```
shared = X25519(b_priv, c_pub)
K      = HKDF-SHA256(ikm=shared, salt="esp32agent-pair-v1", info=c_pub || b_pub, L=32)
mac    = HMAC-SHA256(K, "paired" || client_id)[0:16]
```

### Session

On every connection:

```
okm   = HKDF-SHA256(ikm=K, salt=c_nonce || b_nonce, info="esp32agent-session-v1", L=32)
k_c2b = okm[0:16]    k_b2c = okm[16:32]
mac   = HMAC-SHA256(K, "hello" || c_nonce || b_nonce)[0:16]
```

The PC proves that it holds K with its first DATA frame; until then the board sends nothing more. One computer has the
board at a time.

### DATA

AES-128-GCM with a 12-byte tag:

```
nonce = 'C' (from the PC) or 'B' (from the board) || 7 zero bytes || ctr
aad   = the type and ctr, 5 bytes
```

`ctr` starts at 1 and grows by 1 in each direction. A gap or a repeat ends the link.

The text inside begins with one letter:

- `c`, from the PC: `<id> <command>`
- `r`, from the board: `<id> ok`, `<id> ok <value>` or `<id> err <why>`
- `s`, from the board, once a second: its status, `{"fw":"0.4.0","up":<ms>,"rst":"<why it last restarted>","hid":"ok|off","peer":"<address>","device":<n>,"pairing":<seconds left>,"mtu":<bytes>,"heap":<bytes free>}`.
  `hid` is `ok` while an iPad is connected and takes touches, and `peer` is then its Bluetooth address (12 hex digits, the one it paired
  with).

`internal/board/testdata/vectors.json` has fixed values to test an implementation with.

## Commands

X and Y go from 0 to 32767 over the screen held upright, whichever way round the iPad is.

| command | |
|---|---|
| `touch MS N X Y...` | N fingers (1-5) go down at the first keyframe, move through the others (16 at most, N points each) over MS milliseconds and lift. With one keyframe they stay there for MS |
| `abs X Y [STEP]` | where the first finger is; if it is down, it glides there, by STEP a report |
| `press`, `release` | that finger goes down, or lifts. It lifts by itself after 5 s without a report |
| `press_for MS` | down, and up by itself after MS (60000 at most) |
| `click` | a short tap there |
| `type TEXT` | ASCII, on a US keyboard |
| `key COMBO` | such as `enter`, `cmd+a`; `eject` shows or hides the on-screen keyboard |
| `media N` | a consumer key (HID usage page 0C): 64 is Home on an iPad |
| `device N` | change to the device that paired as N |
| `pair` | `ok <n>`: a new device can pair for 3 minutes, and will be device n. The one before is let go meanwhile, and comes back if nobody pairs |
| `forget N` | that device must pair again |
| `ping` | |
| `logs OFFSET [MAX]` | `ok <next> <end> <text>`: the board's log; read on until next is end |
| `crash` | why it last restarted, and its last crash |
