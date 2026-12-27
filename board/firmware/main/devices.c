#include "app.h"
#include "cJSON.h"
#include "esp_attr.h"
#include "esp_log.h"
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"
#include "freertos/task.h"
#include "nvs.h"
#include <stdio.h>
#include <string.h>
#include <strings.h>

// The devices that belong to this board. The agent registers each one after it has paired, and says what the board cannot
// know: a name, which way round it usually is, and what it is. The last is for the agent alone.

static const char *TAG = "devices";
#define MOST 8 // as many as Bluetooth remembers

typedef struct {
    uint8_t address[7]; // of Bluetooth, its type first
    int8_t turn;        // see turns
    char name[33], info[513]; // no name: this place is free
    uint16_t wait[11];        // see kinds
} device;
EXT_RAM_BSS_ATTR static device all[MOST];

// How long after an action its picture is taken, unless the agent says otherwise for a device and a kind of action, or for a
// single action.
#define WAIT_MS 1000
static const char *const kinds[] = {"tap", "hold", "swipe", "flick", "drag", "pinch", "turn", "type", "key", "home", "back"};
#define KINDS (sizeof kinds / sizeof *kinds)
_Static_assert(KINDS == sizeof all->wait / sizeof *all->wait, "one for each");

// How many quarter turns the picture is from the touch screen. "none" is for a device whose touch screen turns with it.
static const struct { const char *name; int8_t turn; } turns[] = {
    {"none", -1}, {"portrait", 0}, {"landscape", 1}, {"portrait_reversed", 2}, {"landscape_reversed", 3}};
#define ORIENTATIONS "none, portrait, landscape, portrait_reversed or landscape_reversed"
#define UNSET -2
static int8_t session = UNSET; // what the agent has said since the mirroring began: it comes before the device's own

static bool turn_named(const char *name, int8_t *turn) {
    for (int i = 0; name && i < sizeof turns / sizeof *turns; i++)
        if (!strcmp(name, turns[i].name)) return *turn = turns[i].turn, true;
    return false;
}
static const char *turn_name(int turn) {
    for (int i = 0; i < sizeof turns / sizeof *turns; i++)
        if (turns[i].turn == turn) return turns[i].name;
    return "";
}

static device *with_address(const uint8_t a[7]) {
    for (device *d = all; d < all + MOST; d++)
        if (*d->name && !memcmp(d->address, a, 7)) return d;
    return NULL;
}
static device *with_name(const char *name) {
    for (device *d = all; d < all + MOST; d++)
        if (*d->name && !strcasecmp(d->name, name)) return d;
    return NULL;
}
static device *here(void) {
    uint8_t a[7];
    return touch_device(a) ? with_address(a) : NULL;
}

int devices_wait(const char *line) {
    device *d = here();
    if (!strcmp(line, "lift")) line = "drag"; // its end
    size_t n = strcspn(line, " ");
    for (int i = 0; i < KINDS; i++)
        if (n == strlen(kinds[i]) && !strncmp(line, kinds[i], n)) return d ? d->wait[i] : WAIT_MS;
    return 0;
}

// Takes the times in `j`, such as {"flick": 3000}. Returns what is wrong.
static const char *set_waits(const cJSON *j, uint16_t to[KINDS]) {
    for (const cJSON *w = j ? j->child : NULL; w; w = w->next) {
        int i = 0;
        while (i < KINDS && strcmp(w->string ?: "", kinds[i])) i++;
        if (i == KINDS) return "wait_ms is for tap, hold, swipe, flick, drag, pinch, turn, type, key, home and back";
        double ms = cJSON_GetNumberValue(w);
        if (!(ms >= 0 && ms <= WAIT_MOST)) return "each wait_ms is 0 to 15000";
        to[i] = ms;
    }
    return NULL;
}

bool devices_know(const uint8_t address[7]) { return with_address(address); }

bool devices_here(const char **orientation) {
    device *d = here();
    if (d) *orientation = turn_name(session == UNSET ? d->turn : session);
    return d;
}

void devices_session_over(void) { session = UNSET; }

const char *devices_orientation(const char *name) {
    return turn_named(name, &session) ? NULL : "orientation is " ORIENTATIONS;
}

const char *devices_turn(int *turn) {
    device *d = here();
    if (!d) return "this device is not registered yet.\nNEXT: Ask the user what to call it, then call add_device.";
    int t = session == UNSET ? d->turn : session;
    *turn = t < 0 ? 0 : t;
    return NULL;
}

static void save(void) {
    nvs_handle_t h;
    if (nvs_open("board", NVS_READWRITE, &h) != ESP_OK) return;
    for (int i = 0; i < MOST; i++) {
        char key[] = {'d', 'e', 'v', '0' + i, 0};
        if (*all[i].name) nvs_set_blob(h, key, &all[i], sizeof all[i]);
        else nvs_erase_key(h, key);
    }
    nvs_commit(h);
    nvs_close(h);
}

void devices_start(void) {
    nvs_handle_t h;
    if (nvs_open("board", NVS_READONLY, &h) != ESP_OK) return;
    for (int i = 0; i < MOST; i++) {
        char key[] = {'d', 'e', 'v', '0' + i, 0};
        size_t n = sizeof all[i];
        if (nvs_get_blob(h, key, &all[i], &n) != ESP_OK || n != sizeof all[i]) memset(&all[i], 0, sizeof all[i]);
    }
    nvs_close(h);
}

// What is left out stays as it was, or is the usual.
static const char *add(const char *body) {
    uint8_t a[7];
    if (!touch_device(a)) return "no device is connected over Bluetooth: it must be here to be registered";
    static char wrong[96];
    EXT_RAM_BSS_ATTR static device new;
    device *d = with_address(a);
    memset(&new, 0, sizeof new);
    if (d) new = *d;
    else for (int i = 0; i < KINDS; i++) new.wait[i] = WAIT_MS;
    memcpy(new.address, a, 7);
    cJSON *j = cJSON_Parse(body), *turn = cJSON_GetObjectItem(j, "default_orientation");
    const char *name = cJSON_GetStringValue(cJSON_GetObjectItem(j, "name")) ?: new.name;
    const char *info = cJSON_GetStringValue(cJSON_GetObjectItem(j, "info")) ?: new.info;
    device *same = with_name(name);
    const char *e = set_waits(cJSON_GetObjectItem(j, "wait_ms"), new.wait);
    for (device *f = all; !d && f < all + MOST; f++)
        if (!*f->name) d = f;
    if (e) {}
    else if (!cJSON_IsObject(j)) e = "this is not JSON";
    else if (!*name || strlen(name) >= sizeof new.name) e = "it needs a name of up to 32 bytes";
    else if (!*info || strlen(info) >= sizeof new.info) e = "it needs info of up to 512 bytes: what device it is";
    else if ((turn || !*new.name) && !turn_named(cJSON_GetStringValue(turn), &new.turn)) e = "it needs a default_orientation: " ORIENTATIONS;
    else if (same && same != d) e = "another device has this name";
    else if (!d) snprintf(wrong, sizeof wrong, "there are %d devices already: remove one first", MOST), e = wrong;
    if (!e) {
        if (turn) session = UNSET;
        if (name != new.name) strcpy(new.name, name);
        if (info != new.info) strcpy(new.info, info);
        *d = new;
        save();
        ESP_LOGI(TAG, "registered \"%s\", %s", d->name, turn_name(d->turn));
    }
    cJSON_Delete(j);
    return e;
}

static const char *use(const char *name) {
    device *d = with_name(name);
    if (!d) return "no device has this name.\nNEXT: Call list_devices for the names.";
    if (d != here()) {
        if (!touch_expect(d->address)) return "it is not paired with this board any more: pair it again";
        session = UNSET;
    }
    return NULL;
}

static const char *forget(const char *name) {
    device *d = with_name(name);
    if (!d) return "no device has this name.\nNEXT: Call list_devices for the names.";
    touch_forget(d->address);
    memset(d, 0, sizeof *d);
    session = UNSET;
    save();
    return NULL;
}

// While the flash is written the external memory cannot be used, and that is where the caller has its stack.
typedef struct { const char *(*what)(const char *); const char *arg, *wrong; SemaphoreHandle_t done; } errand;
static void run(void *p) {
    errand *e = p;
    e->wrong = e->what(e->arg);
    xSemaphoreGive(e->done);
    vTaskDelete(NULL);
}
static const char *errand_run(const char *(*what)(const char *), const char *arg) {
    errand e = {what, arg, "no memory", xSemaphoreCreateBinary()};
    if (e.done && xTaskCreate(run, "devices", 4096, &e, 5, NULL) == pdPASS) xSemaphoreTake(e.done, portMAX_DELAY);
    if (e.done) vSemaphoreDelete(e.done);
    return e.wrong;
}
const char *devices_register(const char *json) { return errand_run(add, json); }
const char *devices_connect(const char *name) { return errand_run(use, name); }
const char *devices_remove(const char *name) { return errand_run(forget, name); }

char *devices_list(void) {
    uint8_t a[7];
    bool someone = touch_device(a);
    device *now = here();
    cJSON *j = cJSON_CreateObject(), *l = cJSON_AddArrayToObject(j, "devices");
    for (device *d = all; d < all + MOST; d++) {
        if (!*d->name) continue;
        cJSON *o = cJSON_CreateObject();
        cJSON_AddStringToObject(o, "name", d->name);
        cJSON_AddStringToObject(o, "info", d->info);
        cJSON_AddStringToObject(o, "default_orientation", turn_name(d->turn));
        cJSON *w = cJSON_AddObjectToObject(o, "wait_ms");
        for (int i = 0; i < KINDS; i++) cJSON_AddNumberToObject(w, kinds[i], d->wait[i]);
        cJSON_AddBoolToObject(o, "connected", d == now);
        if (d == now) cJSON_AddStringToObject(o, "orientation", turn_name(session == UNSET ? d->turn : session));
        cJSON_AddItemToArray(l, o);
    }
    size_t w, h;
    cJSON_AddBoolToObject(j, "unregistered_device_connected", someone && !now);
    cJSON_AddBoolToObject(j, "mirroring", screen_size(&w, &h));
    if (air_busy())
        cJSON_AddStringToObject(j, "note", "If the picture is dimmed and nothing you do changes it, the device is probably asking for a permission: such "
            "a prompt does not show in the picture. Do not touch the screen: ask the user to look at the device and answer it.");
    char *s = cJSON_PrintUnformatted(j);
    cJSON_Delete(j);
    return s;
}
