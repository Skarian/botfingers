// Build with any C compiler: cc -I../main rtsp_test.c ../main/rtsp.c -o rtsp_test
#include "rtsp.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

static char out[2048];
static int say(rtsp_t *r, const char *m) {
    assert(rtsp_message(m, strlen(m)) == strlen(m));
    assert(rtsp_message(m, strlen(m) - 1) == 0);
    return rtsp_handle(r, m, out, sizeof out);
}
#define HAS(s) assert(strstr(out, s))

int main(void) {
    rtsp_t r = {0};
    say(&r, "OPTIONS * RTSP/1.0\r\nCSeq: 1\r\nRequire: org.wfa.wfd1.0\r\n\r\n");
    HAS("200 OK\r\nCSeq: 1\r\nPublic: org.wfa.wfd1.0");
    HAS("OPTIONS * RTSP/1.0\r\nCSeq: 1\r\n");
    assert(say(&r, "RTSP/1.0 200 OK\r\nCSeq: 1\r\nPublic: org.wfa.wfd1.0, SETUP, PLAY\r\n\r\n") == 0);
    say(&r, "GET_PARAMETER rtsp://localhost/wfd1.0 RTSP/1.0\r\nCSeq: 2\r\nContent-Length: 41\r\n\r\nwfd_video_formats\r\nwfd_client_rtp_ports\r\n");
    HAS("wfd_video_formats: 28 00");
    HAS("wfd_client_rtp_ports: RTP/AVP/UDP;unicast 1028 0 mode=play\r\n");
    assert(!strstr(out, "wfd_audio_codecs"));
    say(&r, "SET_PARAMETER rtsp://localhost/wfd1.0 RTSP/1.0\r\nCSeq: 3\r\nContent-Length: 68\r\n\r\nwfd_presentation_URL: rtsp://192.168.4.2/wfd1.0/streamid=0 none   \r\n");
    say(&r, "SET_PARAMETER rtsp://localhost/wfd1.0 RTSP/1.0\r\nCSeq: 4\r\nContent-Length: 27\r\n\r\nwfd_trigger_method: SETUP\r\n");
    HAS("SETUP rtsp://192.168.4.2/wfd1.0/streamid=0 RTSP/1.0\r\nCSeq: 2\r\nTransport: RTP/AVP/UDP;unicast;client_port=1028\r\n");
    say(&r, "RTSP/1.0 200 OK\r\nCSeq: 2\r\nSession: 12ab;timeout=30\r\nTransport: x\r\n\r\n");
    HAS("PLAY rtsp://192.168.4.2/wfd1.0/streamid=0 RTSP/1.0\r\nCSeq: 3\r\nSession: 12ab\r\n\r\n");
    assert(!r.playing);
    say(&r, "RTSP/1.0 200 OK\r\nCSeq: 3\r\n\r\n");
    assert(r.playing);
    say(&r, "GET_PARAMETER rtsp://localhost/wfd1.0 RTSP/1.0\r\nCSeq: 5\r\n\r\n");
    assert(!strcmp(out, "RTSP/1.0 200 OK\r\nCSeq: 5\r\n\r\n"));
    assert(say(&r, "RTSP/1.0 454 Session Not Found\r\nCSeq: 9\r\n\r\n") == -1);
    // It asks to stop: first the answer, then our end of the session.
    static rtsp_t e = {.cseq = 7, .url = "rtsp://x/streamid=0", .session = "42"};
    const char stop[] = "SET_PARAMETER rtsp://localhost/wfd1.0 RTSP/1.0\r\nCSeq: 9\r\nContent-Length: 30\r\n\r\nwfd_trigger_method: TEARDOWN\r\n";
    int n = say(&e, stop);
    assert(!strcmp(out, "RTSP/1.0 200 OK\r\nCSeq: 9\r\n\r\nTEARDOWN rtsp://x/streamid=0 RTSP/1.0\r\nCSeq: 8\r\nSession: 42\r\n\r\n"));
    assert(n == (int)strlen(out) && e.ended);
    puts("ok");
}
