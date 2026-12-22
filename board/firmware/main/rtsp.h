#pragma once
#include <stdbool.h>
#include <stddef.h>

#define RTP_PORT 1028

// The Miracast control conversation, seen from the display. It does no input or output of its own.
typedef struct {
    int cseq, setup, play; // the numbers of our requests, 0 before they are sent
    char url[160], session[64];
    bool playing, ended;
} rtsp_t;

// Length of the first whole message in buf, or 0 if there is more to come.
size_t rtsp_message(const char *buf, size_t len);
// Takes one message (a string) and writes what to send back. Returns its length, -1 if the phone refused something.
int rtsp_handle(rtsp_t *r, const char *msg, char *out, size_t cap);
// Writes a request for a key frame, and returns its length.
int rtsp_ask_key(rtsp_t *r, char *out, size_t cap);
// Writes our own end of the session, and returns its length.
int rtsp_teardown(rtsp_t *r, char *out, size_t cap);
