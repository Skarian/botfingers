// The computer's link (docs/board-protocol.md): X25519 pairing, HKDF session keys, AES-128-GCM frames. On mbedtls alone,
// so tests/ can run it on a computer.
#pragma once
#include <stddef.h>
#include <stdint.h>
#include <stdbool.h>

#ifdef __cplusplus
extern "C" {
#endif

enum { FRAME_PAIR = 0x01, FRAME_PAIRED = 0x81, FRAME_HELLO = 0x02, FRAME_WELCOME = 0x82, FRAME_DATA = 0x10,
       FRAME_ERROR = 0xE0 };
#define ID_LEN 16
#define KEY_LEN 32
#define NONCE_LEN 16
#define MAC_LEN 16
#define TAG_LEN 12
#define HDR_LEN 5          // type + ctr
#define SEAL_OVERHEAD (HDR_LEN + TAG_LEN)

// Fills p with n random bytes; provided by the caller (the board's RNG, or a test's).
void crypto_random(uint8_t *p, size_t n);
// Board side of pairing: b_priv is 32 random bytes. Writes b_pub and the shared key K. False on bad input.
bool crypto_pair(const uint8_t b_priv[32], const uint8_t c_pub[32], uint8_t b_pub[32], uint8_t k[KEY_LEN]);
// Session keys from K and both nonces.
bool crypto_session(const uint8_t k[KEY_LEN], const uint8_t c_nonce[16], const uint8_t b_nonce[16],
                 uint8_t k_c2b[16], uint8_t k_b2c[16]);
// HMAC-SHA256(key, a || b)[0:16].
void crypto_mac(const uint8_t k[KEY_LEN], const char *label, const uint8_t *a, size_t alen, const uint8_t *b,
             size_t blen, uint8_t out[MAC_LEN]);
// Seals plain into out (room for n + SEAL_OVERHEAD); stream is 'C' (from the computer) or 'B' (from the board). Returns the frame length.
size_t crypto_seal(const uint8_t key[16], uint8_t type, char stream, uint32_t ctr, const uint8_t *plain, size_t n,
                uint8_t *out);
// Opens a frame into plain (room for n - SEAL_OVERHEAD). Returns the plain length, or -1 if it does not verify.
int crypto_open(const uint8_t key[16], char stream, const uint8_t *frame, size_t n, uint32_t *ctr, uint8_t *plain);

#ifdef __cplusplus
}
#endif
