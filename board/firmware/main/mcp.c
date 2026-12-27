#include "app.h"
#include "cJSON.h"
#include "esp_heap_caps.h"
#include "esp_http_server.h"
#include "esp_log.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "mbedtls/base64.h"
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// What an agent talks to: an MCP server (JSON-RPC 2.0 over HTTP). POST one message to /mcp, get one answer; it remembers
// nothing about the agent. The tools and their descriptions are in tools.json. One call at a time: the web server is one task.

static const char *TAG = "mcp";
extern const char tools[] asm("_binary_tools_json_start");

#define INSTRUCTIONS \
    "Drives the user's real iPads, iPhones and Android devices, one at a time. When the user names one (\"my ipad\"), call connect with that name first: it " \
    "checks the connections and returns the screen. Then loop: look at the last picture, do one action, look at the picture it " \
    "returns (no separate screenshot needed). Coordinates are pixels of the last picture, x from its left and y from its top. " \
    "To scroll, swipe; use flick only to go far. " \
    "On an iPad, a dimmed picture that nothing changes means that the device is asking for a permission: such a prompt does not show. Do not touch the " \
    "screen then: ask the user to look at the device and answer it. " \
    "An error says what happened, then NEXT: what you or the user must do. Follow NEXT; don't just repeat the call."
#define AGAIN "\nNEXT: Call connect: it says what the user must do."

// The answer that is being written. In the external memory: a picture takes 100 KB.
static struct { char *at; size_t n, room; bool full; } out;

static char *more(size_t n) {
    if (out.n + n > out.room) {
        size_t room = out.n + n + 8192;
        char *b = heap_caps_realloc(out.at, room, MALLOC_CAP_SPIRAM);
        if (!b) return out.full = true, NULL;
        out.at = b, out.room = room;
    }
    return out.at + out.n;
}
static void put(const char *s) {
    size_t n = strlen(s);
    char *to = more(n);
    if (to) memcpy(to, s, n), out.n += n;
}
static void put_json(cJSON *j) { // and frees it
    char *s = cJSON_PrintUnformatted(j);
    if (s) put(s);
    else out.full = true;
    cJSON_free(s);
    cJSON_Delete(j);
}

// A tool's result: put("{\"content\":["), then pictures if there are any, then a text.
static void add_picture(const uint8_t *jpeg, size_t size) {
    put("{\"type\":\"image\",\"mimeType\":\"image/jpeg\",\"data\":\"");
    size_t room = size / 3 * 4 + 8, n = 0;
    char *to = more(room);
    if (to && !mbedtls_base64_encode((unsigned char *)to, room, &n, jpeg, size)) out.n += n;
    else out.full = true;
    put("\"},");
}
static void add_text(const char *text, bool wrong) {
    put("{\"type\":\"text\",\"text\":");
    put_json(cJSON_CreateStringReference(text));
    put(wrong ? "}],\"isError\":true}" : "}],\"isError\":false}");
}
static void say(const char *text, bool wrong) { put("{\"content\":["), add_text(text, wrong); }

// The screen from now on, after `said`. held: see touch_held().
static void show(const char *said, int held) {
    int behind = sink_catch_up();
    screen_catch_up();
    size_t w = 0, h = 0, size;
    const uint8_t *jpeg = screen_jpeg(&size);
    EXT_RAM_BSS_ATTR static char text[1200];
    const char *way;
    if (!size || !screen_size(&w, &h)) {
        snprintf(text, sizeof text, "%s There is no picture: the device does not mirror its screen." AGAIN, said);
        return say(text, true);
    }
    int n = snprintf(text, sizeof text, "%s Screen %ux%u", said, (unsigned)w, (unsigned)h);
    if (devices_here(&way)) n += snprintf(text + n, sizeof text - n, ", orientation %s", way);
    n += snprintf(text + n, sizeof text - n, ".");
    if (held > 200)
        n += snprintf(text + n, sizeof text - n, "\nThe Bluetooth link stalled and the finger or key stayed down %d ms longer than it should: "
            "a tap may have become a long press. Check the picture before you go on.", held);
    if (behind)
        snprintf(text + n, sizeof text - n, "\nThe video is late: this picture is %d ms old. Take a screenshot before you act on it.", behind);
    put("{\"content\":["), add_picture(jpeg, size), add_text(text, false);
}

// A long screen, about half of it at a time.
static void capture(int swipes, bool up) {
    size_t w, h, size;
    if (!screen_size(&w, &h)) return say("the device does not mirror its screen." AGAIN, true);
    char line[60], text[300];
    int y = h * 7 / 10, to = h * 3 / 10, n = 0;
    snprintf(line, sizeof line, "swipe %d %d %d %d", (int)w / 2, up ? to : y, (int)w / 2, up ? y : to);
    const char *e = NULL;
    put("{\"content\":[");
    for (;; n++) {
        if (n) vTaskDelay(pdMS_TO_TICKS(devices_wait(line)));
        air_catch_up(), sink_catch_up(), screen_catch_up();
        const uint8_t *jpeg = screen_jpeg(&size);
        if (!size) break;
        add_picture(jpeg, size);
        if (n == swipes || (e = touch_do(line))) { n++; break; }
    }
    snprintf(text, sizeof text, "%d pictures, in order; the last one is the screen now, %ux%u. If the last ones show the same, that is the end.%s%s", n,
        (unsigned)w, (unsigned)h, e ? " It stopped early: " : "", e ?: "");
    add_text(text, e);
}

static char wrong[200]; // what is, in a call

static bool number(const cJSON *a, const char *name, double *v) {
    const cJSON *j = cJSON_GetObjectItemCaseSensitive(a, name);
    char *end = "";
    *v = cJSON_IsString(j) && *j->valuestring ? strtod(j->valuestring, &end) : cJSON_IsNumber(j) ? j->valuedouble : NAN;
    return isfinite(*v) && fabs(*v) < 1e6 && !*end;
}

// Adds numbers of the call to an action's line. names: such as "x y"; after a "?" they may be missing, and count as `other`.
static bool add(char *line, size_t room, const cJSON *a, const char *names, double other) {
    char name[24];
    bool may = false;
    for (int n; *names; names += n + (names[n] == ' ')) {
        may |= *names == '?';
        names += *names == '?';
        n = strcspn(names, " ");
        snprintf(name, sizeof name, "%.*s", n, names);
        double v = other;
        if (!(may && !cJSON_GetObjectItemCaseSensitive(a, name)) && !number(a, name, &v)) {
            snprintf(wrong, sizeof wrong, "%s must be a number. Nothing was sent.\nNEXT: Call it again with one.", name);
            return false;
        }
        size_t l = strlen(line);
        snprintf(line + l, room - l, fmod(v, 1) ? " %.2f" : " %.0f", v);
    }
    return true;
}

static bool lasting(const cJSON *a, char *line, size_t room) {
    double ms;
    if (!cJSON_GetObjectItemCaseSensitive(a, "duration_ms")) return true;
    if (!number(a, "duration_ms", &ms)) return strcpy(wrong, "duration_ms must be a number. Nothing was sent."), false;
    size_t l = strlen(line);
    snprintf(line + l, room - l, " ms=%d", (int)ms);
    return true;
}

// The tool's action as a line for touch_do(), or an empty one if it is no action. false: see `wrong`.
static bool action(const char *tool, const cJSON *a, char *line, size_t room) {
    *line = 0;
#define IS(name) (!strcmp(tool, name))
#define LINE(name, names, other) (strcpy(line, name), add(line, room, a, names, other))
    if (IS("tap")) return LINE("tap", "x y ?count", 1);
    if (IS("longpress")) return LINE("hold", "x y ?duration_ms", 1000);
    if (IS("swipe")) return LINE(cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(a, "flick")) ? "flick" : "swipe", "x1 y1 x2 y2 ?fingers", 1);
    if (IS("pinch")) return LINE("pinch", "x y scale", 0) && lasting(a, line, room);
    if (IS("rotate")) return LINE("turn", "x y degrees", 0) && lasting(a, line, room);
    if (IS("lift")) return strcpy(line, "lift"), true;
    if (IS("press_home")) return strcpy(line, "home"), true;
    if (IS("press_key")) {
        const char *key = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(a, "key"));
        if (key && !strcmp(key, "back")) strcpy(line, "back");
        else snprintf(line, room, "key %s", key ?: "");
        return true;
    }
    if (IS("drag")) {
        if (!LINE("drag", "?hold_ms", 0)) return false;
        const cJSON *path = cJSON_GetObjectItemCaseSensitive(a, "path");
        for (const cJSON *p = cJSON_IsArray(path) ? path->child : NULL; p; p = p->next) {
            size_t l = strlen(line);
            if (!cJSON_IsNumber(p) || fabs(p->valuedouble) >= 1e6) return strcpy(wrong, "path must be numbers: x1, y1, x2, y2, ... Nothing was sent."), false;
            snprintf(line + l, room - l, fmod(p->valuedouble, 1) ? " %.2f" : " %.0f", p->valuedouble);
        }
        if (!lasting(a, line, room)) return false;
        if (cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(a, "keep_down"))) strlcat(line, " keep", room);
    }
    return true;
}

static const char *type(const char *text) {
    if (!text || !*text) return "text is missing. Nothing was typed.";
    if (strlen(text) > 1500) return "the text is too long. Nothing was typed.\nNEXT: Type it in parts of up to 1500 characters.";
    for (const char *c = text; *c; c++)
        if (*c < ' ' || *c > '~') return "only the characters of a US keyboard can be typed, and no line breaks. Nothing was typed.\nNEXT: Leave the others out; press_key enter makes a new line.";
    char line[420];
    const char *e = NULL;
    for (size_t n; *text && !e; text += n) {
        n = strnlen(text, 400);
        snprintf(line, sizeof line, "type %.*s", (int)n, text);
        e = touch_do(line);
    }
    return e;
}

static const char *connect_to(const cJSON *a) {
    const char *name = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(a, "device"));
    const char *way = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(a, "orientation"));
    const char *e = name && *name ? devices_connect(name) : NULL;
    if (e) return e;
    uint8_t who[7];
    size_t w, h;
    // A device that knows the board comes by itself, often within a second or two.
    for (int i = 0; i < 100 && !touch_device(who); i++) vTaskDelay(pdMS_TO_TICKS(100));
    if (!touch_device(who))
        return "the board's Bluetooth is not connected to the device.\nNEXT: Ask the user to open the Bluetooth settings on the device and tap \"" NAME "\". Then "
               "call connect again. A device that is not in list_devices needs pair_device first.";
    const char *now;
    if (!devices_here(&now))
        return "a device is connected that has no name yet.\nNEXT: Ask the user what to call it, then call add_device.";
    for (int i = 0; i < 50 && !screen_size(&w, &h); i++) vTaskDelay(pdMS_TO_TICKS(100));
    if (!screen_size(&w, &h))
        return "touch is connected, but the device does not mirror its screen.\nNEXT: Ask the user to start it. iPad or iPhone: Control Center, Screen Mirroring, \"" NAME "\". "
               "Samsung: Quick Settings, Smart View, \"" NAME "\"; other Android devices call it Cast. Then call connect again.";
    return way && *way ? devices_orientation(way) : NULL;
}

static void call(const char *tool, const cJSON *a) {
    char line[300];
    double wait = -1;
    const char *e = NULL, *text = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(a, "text"));
    const char *name = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(a, "name")) ?: "";
    ESP_LOGI(TAG, "%s", tool);
    if (cJSON_GetObjectItemCaseSensitive(a, "wait_ms") && !IS("add_device") && (!number(a, "wait_ms", &wait) || wait < 0 || wait > WAIT_MOST))
        return say("wait_ms is 0 to 15000. Nothing was sent.", true);
    if (IS("screenshot")) return vTaskDelay(pdMS_TO_TICKS(wait < 0 ? 0 : (int)wait)), air_catch_up(), show("The screen now.", 0);
    if (IS("connect")) return (e = connect_to(a)) ? say(e, true) : (air_catch_up(), show("Connected.", 0));
    if (IS("scroll_capture")) {
        double n = 3;
        const char *way = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(a, "direction")) ?: "down";
        if (cJSON_GetObjectItemCaseSensitive(a, "swipes") && (!number(a, "swipes", &n) || n < 1 || n > 8)) return say("swipes is 1 to 8. Nothing was sent.", true);
        return capture(n, !strcmp(way, "up"));
    }
    if (IS("pair_device")) {
        touch_pair();
        return say("For 3 minutes a new device may pair.\nNEXT: Ask the user to open the Bluetooth settings on the device, tap \"" NAME "\" and accept. "
            "Then ask what to call it, and call add_device.", false);
    }
    if (IS("list_devices") || IS("add_device") || IS("remove_device")) {
        if (IS("remove_device")) e = devices_remove(name);
        if (IS("add_device")) {
            char *body = cJSON_PrintUnformatted(a);
            e = body ? devices_register(body) : "no memory";
            cJSON_free(body);
        }
        char *list = e ? NULL : devices_list();
        say(e ?: list ?: "no memory", !list);
        free(list);
        return;
    }
    if (IS("set_orientation")) {
        e = devices_orientation(cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(a, "orientation")));
        return say(e ?: "From now on touches go by this orientation, until the mirroring ends.", e);
    }
    if (IS("type_text")) strcpy(line, "type"), e = type(text);
    else if (!action(tool, a, line, sizeof line)) e = wrong;
    else if (!*line) e = "there is no such tool";
    else e = touch_do(line);
    if (e) return say(e, true);
    vTaskDelay(pdMS_TO_TICKS(wait < 0 ? devices_wait(line) : (int)wait));
    air_catch_up();
    show("Done.", touch_held());
}

static bool allowed(httpd_req_t *r) {
    char given[64] = "";
    const char *key = home_key();
    httpd_req_get_hdr_value_str(r, "Authorization", given, sizeof given);
    size_t n = strlen(key);
    int other = strncmp(given, "Bearer ", 7) || strlen(given) != 7 + n;
    for (size_t i = 0; i < n; i++) other |= given[7 + i] ^ key[i]; // always as long, so that the time does not tell
    return !other;
}

static esp_err_t message(httpd_req_t *r) {
    if (!allowed(r)) return httpd_resp_send_err(r, HTTPD_401_UNAUTHORIZED, "missing or wrong key: send \"Authorization: Bearer KEY\"");
    int64_t t = esp_timer_get_time();
    char *body = r->content_len && r->content_len <= 16384 ? heap_caps_malloc(r->content_len + 1, MALLOC_CAP_SPIRAM) : NULL;
    if (!body) return httpd_resp_send_err(r, HTTPD_400_BAD_REQUEST, "send one JSON-RPC message of up to 16 KB");
    for (int n = 0, k; n < r->content_len; n += k)
        if ((k = httpd_req_recv(r, body + n, r->content_len - n)) <= 0) return free(body), ESP_FAIL;
    body[r->content_len] = 0;
    cJSON *m = cJSON_Parse(body);
    free(body);
    cJSON *id = cJSON_GetObjectItemCaseSensitive(m, "id"), *p = cJSON_GetObjectItemCaseSensitive(m, "params");
    const char *method = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(m, "method")) ?: "";
    if (cJSON_IsObject(m) && !id) { // a notification
        cJSON_Delete(m);
        httpd_resp_set_status(r, "202 Accepted");
        return httpd_resp_send(r, NULL, 0);
    }
    out.n = 0, out.full = false;
    put("{\"jsonrpc\":\"2.0\",\"id\":");
    if (id) put_json(cJSON_Duplicate(id, true));
    else put("null");
    if (!cJSON_IsObject(m)) put(",\"error\":{\"code\":-32700,\"message\":\"parse error\"}");
    else if (!strcmp(method, "tools/call")) {
        const char *tool = cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(p, "name"));
        put(",\"result\":");
        call(tool ?: "", cJSON_GetObjectItemCaseSensitive(p, "arguments"));
    } else if (!strcmp(method, "tools/list")) put(",\"result\":{\"tools\":"), put(tools), put("}");
    else if (!strcmp(method, "ping")) put(",\"result\":{}");
    else if (!strcmp(method, "initialize")) {
        cJSON *a = cJSON_CreateObject(), *s;
        cJSON_AddStringToObject(a, "protocolVersion", cJSON_GetStringValue(cJSON_GetObjectItemCaseSensitive(p, "protocolVersion")) ?: "2025-06-18");
        cJSON_AddObjectToObject(cJSON_AddObjectToObject(a, "capabilities"), "tools");
        cJSON_AddStringToObject(s = cJSON_AddObjectToObject(a, "serverInfo"), "name", "botfingers");
        cJSON_AddStringToObject(s, "version", "1");
        cJSON_AddStringToObject(a, "instructions", INSTRUCTIONS);
        put(",\"result\":"), put_json(a);
    } else put(",\"error\":{\"code\":-32601,\"message\":\"method not found\"}");
    put("}");
    esp_err_t e;
    if (out.full) e = httpd_resp_send_err(r, HTTPD_500_INTERNAL_SERVER_ERROR, "no memory");
    else {
        httpd_resp_set_type(r, "application/json");
        int64_t made = esp_timer_get_time();
        e = httpd_resp_send(r, out.at, out.n);
        ESP_LOGI(TAG, "%s: made in %d ms, %u bytes sent in %d ms", method, (int)((made - t) / 1000), (unsigned)out.n, (int)((esp_timer_get_time() - made) / 1000));
    }
    cJSON_Delete(m); // `method` is in it
    free(out.at);
    memset(&out, 0, sizeof out);
    return e;
}

void mcp_start(void) {
    httpd_handle_t s;
    httpd_config_t c = HTTPD_DEFAULT_CONFIG();
    c.stack_size = 6144;
    c.core_id = 1;       // where pictures are made
    c.task_priority = 6; // above decoding, or it would have to wait for a pause in the video
    c.task_caps = MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT;
    c.max_open_sockets = 2;
    c.lru_purge_enable = true;
    ESP_ERROR_CHECK(httpd_start(&s, &c));
    ESP_ERROR_CHECK(httpd_register_uri_handler(s, &(httpd_uri_t){.uri = "/mcp", .method = HTTP_POST, .handler = message}));
}
