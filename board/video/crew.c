// The second processor for the Rust parts: a task on processor 0 that does what the task on processor 1
// gives it. It ranks below the network's tasks.
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"
#include "freertos/task.h"

static TaskHandle_t helper;
static SemaphoreHandle_t done;
static void (*work)(void *);
static void *work_arg;

static void help(void *arg) {
    for (;;) {
        ulTaskNotifyTake(pdTRUE, portMAX_DELAY);
        work(work_arg);
        xSemaphoreGive(done);
    }
}

void crew_start(void) {
    if (helper) return;
    done = xSemaphoreCreateBinary();
    configASSERT(done && xTaskCreatePinnedToCore(help, "helper", 4096, NULL, 3, &helper, 0) == pdPASS);
}

void crew_other(void (*f)(void *), void *arg) {
    configASSERT(xPortGetCoreID() == 1);
    work = f;
    work_arg = arg;
    xTaskNotifyGive(helper);
}

void crew_wait(void) { xSemaphoreTake(done, portMAX_DELAY); }
