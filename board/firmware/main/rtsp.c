#include "rtsp.h"
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#ifdef _WIN32
#define strncasecmp _strnicmp
#else
#include <strings.h>
#endif

typedef struct {
    char *p;
    size_t left;
    int n;
} out_t;
static void say(out_t *o, const char *fmt, ...) {
    va_list a;
    va_start(a, fmt);
    int n = vsnprintf(o->p + o->n, o->left - o->n, fmt, a);
    va_end(a);
    o->n += n < (int)o->left - o->n ? n : (int)o->left - o->n - 1;
}

// The value of a line "name: value" in the headers or the body, copied up to the end of the line.
static bool value(const char *msg, const char *name, char *v, size_t cap) {
    size_t n = strlen(name);
    for (const char *l = msg; l && *l; l = strstr(l, "\r\n"), l = l ? l + 2 : l) {
        if (strncasecmp(l, name, n) || l[n] != ':') continue;
        l += n + 1;
        while (*l == ' ') l++;
        size_t len = strcspn(l, "\r\n");
        if (len >= cap) len = cap - 1;
        memcpy(v, l, len);
        v[len] = 0;
        return true;
    }
    return false;
}

size_t rtsp_message(const char *buf, size_t len) {
    for (size_t i = 0; i + 4 <= len; i++) {
        if (memcmp(buf + i, "\r\n\r\n", 4)) continue;
        char head[1024], v[16];
        size_t h = i + 4 < sizeof head ? i + 4 : sizeof head - 1;
        memcpy(head, buf, h);
        head[h] = 0;
        size_t body = value(head, "Content-Length", v, sizeof v) ? strtoul(v, NULL, 10) : 0;
        return i + 4 + body <= len ? i + 4 + body : 0;
    }
    return 0;
}

static const char *const capability[][2] = {
    // Baseline and high profile, level 3.1. CEA: 640x480p60 (every phone must have it) and 1280x720p24 (p30 leaves the decoder no time to catch up). VESA: 800x600p30.
    // Handheld: 800x480, 854x480, 864x480, 640x360, 960x540 and 848x480, all p30.
    {"wfd_video_formats", "28 00 02 01 00008001 00000001 00000555 00 0000 0000 00 none none"},
    // Sound is not used, but Android ends a session without any. LPCM (48 kHz, stereo), which every phone must have, was half of
    // all that an S23+ sent; AAC is a tenth of that.
    {"wfd_audio_codecs", "AAC 00000001 00, LPCM 00000002 00"},
    {"wfd_client_rtp_ports", "RTP/AVP/UDP;unicast 1028 0 mode=play"},
    {"wfd_content_protection", "none"},
    {"wfd_display_edid", "none"},
    {"wfd_coupled_sink", "none"},
    {"wfd_uibc_capability", "none"},
    {"wfd_standby_resume_capability", "none"},
    {"wfd_connector_type", "05"},
    {"wfd_idr_request_capability", "1"},
};

int rtsp_handle(rtsp_t *r, const char *msg, char *out, size_t cap) {
    out_t o = {out, cap, 0};
    char seq[16] = "0", v[160];
    value(msg, "CSeq", seq, sizeof seq);
    out[0] = 0;

    if (!strncmp(msg, "RTSP/1.0 ", 9)) { // an answer to one of ours
        if (atoi(msg + 9) != 200) return -1;
        int n = atoi(seq);
        if (n == r->setup && !r->play) {
            if (!value(msg, "Session", r->session, sizeof r->session)) return -1;
            r->session[strcspn(r->session, "; ")] = 0;
            r->play = ++r->cseq;
            say(&o, "PLAY %s RTSP/1.0\r\nCSeq: %d\r\nSession: %s\r\n\r\n", r->url, r->play, r->session);
        } else if (n == r->play && r->play) {
            r->playing = true;
        }
        return o.n;
    }

    const char *body = strstr(msg, "\r\n\r\n");
    body = body ? body + 4 : "";
    if (!strncmp(msg, "OPTIONS", 7)) {
        say(&o, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nPublic: org.wfa.wfd1.0, SET_PARAMETER, GET_PARAMETER\r\n\r\n", seq);
        if (!r->cseq) say(&o, "OPTIONS * RTSP/1.0\r\nCSeq: %d\r\nRequire: org.wfa.wfd1.0\r\n\r\n", ++r->cseq);
    } else if (!strncmp(msg, "GET_PARAMETER", 13)) {
        char b[1024];
        out_t c = {b, sizeof b, 0};
        b[0] = 0;
        for (size_t i = 0; i < sizeof capability / sizeof *capability; i++) {
            size_t n = strlen(capability[i][0]);
            for (const char *l = body; l && *l; l = strstr(l, "\r\n"), l = l ? l + 2 : l)
                if (!strncmp(l, capability[i][0], n) && strchr("\r\n :", l[n]))
                    say(&c, "%s: %s\r\n", capability[i][0], capability[i][1]);
        }
        say(&o, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n", seq);
        if (c.n) say(&o, "Content-Type: text/parameters\r\nContent-Length: %d\r\n", c.n);
        say(&o, "\r\n%s", b);
    } else if (!strncmp(msg, "SET_PARAMETER", 13)) {
        say(&o, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", seq);
        if (value(body, "wfd_presentation_URL", v, sizeof v)) {
            v[strcspn(v, " ")] = 0;
            snprintf(r->url, sizeof r->url, "%s", v);
        }
        if (value(body, "wfd_trigger_method", v, sizeof v)) {
            if (!strcmp(v, "SETUP") && r->url[0]) {
                r->setup = ++r->cseq;
                say(&o, "SETUP %s RTSP/1.0\r\nCSeq: %d\r\nTransport: RTP/AVP/UDP;unicast;client_port=%d\r\n\r\n", r->url,
                    r->setup, RTP_PORT);
            } else if (!strcmp(v, "TEARDOWN")) {
                o.n += rtsp_teardown(r, out + o.n, cap - o.n);
            }
        }
    } else {
        say(&o, "RTSP/1.0 501 Not Implemented\r\nCSeq: %s\r\n\r\n", seq);
    }
    return o.n;
}

int rtsp_ask_key(rtsp_t *r, char *out, size_t cap) {
    out_t o = {out, cap, 0};
    static const char body[] = "wfd_idr_request\r\n";
    say(&o, "SET_PARAMETER rtsp://localhost/wfd1.0 RTSP/1.0\r\nCSeq: %d\r\nSession: %s\r\nContent-Type: text/parameters\r\nContent-Length: %d\r\n\r\n%s",
        ++r->cseq, r->session, (int)sizeof body - 1, body);
    return o.n;
}

int rtsp_teardown(rtsp_t *r, char *out, size_t cap) {
    out_t o = {out, cap, 0};
    say(&o, "TEARDOWN %s RTSP/1.0\r\nCSeq: %d\r\nSession: %s\r\n\r\n", r->url, ++r->cseq, r->session);
    r->ended = true;
    return o.n;
}
