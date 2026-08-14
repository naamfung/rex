//go:build darwin

package main

/*
#include <stdint.h>
#include <dispatch/dispatch.h>

extern void rexDesktopMainHeartbeat(void);

static dispatch_source_t rex_main_heartbeat_timer;

static void rex_main_heartbeat_handler(void *ctx) {
	rexDesktopMainHeartbeat();
}

static void rex_start_main_heartbeat(uint64_t interval_ms) {
	if (rex_main_heartbeat_timer != NULL) {
		return;
	}
	rex_main_heartbeat_timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, dispatch_get_main_queue());
	dispatch_set_context(rex_main_heartbeat_timer, NULL);
	dispatch_source_set_event_handler_f(rex_main_heartbeat_timer, rex_main_heartbeat_handler);
	dispatch_source_set_timer(rex_main_heartbeat_timer, dispatch_time(DISPATCH_TIME_NOW, 0), interval_ms * NSEC_PER_MSEC, 100 * NSEC_PER_MSEC);
	dispatch_resume(rex_main_heartbeat_timer);
}

static void rex_stop_main_heartbeat(void) {
	if (rex_main_heartbeat_timer == NULL) {
		return;
	}
	dispatch_source_cancel(rex_main_heartbeat_timer);
	rex_main_heartbeat_timer = NULL;
}
*/
import "C"

import "time"

func mainThreadWatchdogSupported() bool {
	return true
}

func startNativeMainThreadHeartbeat(intervalMS uint64) {
	C.rex_start_main_heartbeat(C.uint64_t(intervalMS))
}

func stopNativeMainThreadHeartbeat() {
	C.rex_stop_main_heartbeat()
}

//export rexDesktopMainHeartbeat
func rexDesktopMainHeartbeat() {
	recordMainThreadHeartbeat(time.Now())
}
