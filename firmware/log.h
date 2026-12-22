#pragma once
#include <Arduino.h>

// One line, to USB serial and to the log in memory. No secrets: anyone paired can read it.
void log_line(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
// `logs OFFSET [MAX]`: "ok <next> <end> <text>", a line's end escaped as \n. Read on until next == end.
String log_page(const String &arg);
