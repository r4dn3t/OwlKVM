#ifndef OWLKVM_MENUBAR_DARWIN_H
#define OWLKVM_MENUBAR_DARWIN_H

#include <stdbool.h>

typedef void (*menubar_action_cb)(int action_id);
typedef void (*menubar_extend_cb)(char *device, char *monitor);
typedef void (*menubar_profile_cb)(char *profile_id);

enum {
    MB_ACTION_TOGGLE_GAZE    = 1,
    MB_ACTION_CALIBRATE      = 2,
    MB_ACTION_OPEN_CONFIG    = 3,
    MB_ACTION_OPEN_A11Y      = 4,
    MB_ACTION_OPEN_CAM       = 5,
    MB_ACTION_TOGGLE_LOGIN   = 6,
    MB_ACTION_QUIT           = 7,
    MB_ACTION_OWNER_SETTINGS = 8,
    MB_ACTION_CLIENTS        = 9,
    MB_ACTION_LAYOUT         = 10,
    MB_ACTION_TOGGLE_EDGE    = 11,
    MB_ACTION_TOGGLE_OWL     = 12,
    MB_ACTION_STOP_EXTEND    = 13,
    MB_ACTION_PROFILES       = 14,
    MB_ACTION_TOGGLE_KVM     = 15
};

void menubar_run(menubar_action_cb cb, menubar_extend_cb extend_cb, menubar_profile_cb profile_cb);
void menubar_update(const char *bar_title, const char *status_line, bool gaze_on, bool edge_on, bool owl_on, bool launch_at_login);
void menubar_set_kvm_enabled(bool enabled);
void menubar_set_extending(bool active, const char *label);
void menubar_update_extend_targets(const char *json_str);
void menubar_update_profiles(const char *json_str);
void menubar_open_webview(const char *url_str, const char *title_str);
void menubar_quit(void);

#endif
