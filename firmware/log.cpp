#include "log.h"
#include <stdarg.h>
#include "logring.h"

const size_t PAGE_MAX = 400;  // with its header this fits one reply
static char buf[8192];
static logring ring = {buf, sizeof buf, 0, 0};
static portMUX_TYPE mux = portMUX_INITIALIZER_UNLOCKED;

void log_line(const char *fmt, ...) {
  char line[300];
  uint32_t ms = millis();
  int n = snprintf(line, sizeof line, "[%lu.%03lu] ", (unsigned long)(ms / 1000), (unsigned long)(ms % 1000));
  va_list ap;
  va_start(ap, fmt);
  vsnprintf(line + n, sizeof line - n, fmt, ap);
  va_end(ap);
  Serial.println(line);
  portENTER_CRITICAL(&mux);
  logring_add(&ring, line);
  portEXIT_CRITICAL(&mux);
}

String log_page(const String &arg) {
  static char page[PAGE_MAX + 1];
  unsigned long from = 0, most = PAGE_MAX;
  sscanf(arg.c_str(), "%lu %lu", &from, &most);
  most = constrain(most, 16UL, (unsigned long)PAGE_MAX);
  portENTER_CRITICAL(&mux);
  uint32_t next = logring_read(&ring, from, page, most + 1), end = ring.end;
  portEXIT_CRITICAL(&mux);
  return String("ok ") + next + " " + end + " " + page;
}
