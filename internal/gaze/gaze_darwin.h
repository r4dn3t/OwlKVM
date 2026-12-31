#ifndef LANKVM_GAZE_DARWIN_H
#define LANKVM_GAZE_DARWIN_H

#include <stdbool.h>
#include <stdint.h>

typedef struct {
    bool face_found;
    double yaw;
    double pitch;
    double pupil_x;
    double pupil_y;
    bool face_enrolled;
    bool owner_matched;
    double face_distance;
    int64_t timestamp_ms;
} GazeSample;

// Returns: 0 = not determined, 1 = denied/restricted, 2 = authorized
int gaze_camera_auth_status(void);
// Requests camera access synchronously (blocks until user responds); returns true if granted.
bool gaze_request_camera_access(void);

// Starts camera capture + Apple Vision face/pupil tracking at target_fps. Returns 0 on success.
int gaze_start(int target_fps);
void gaze_stop(void);
GazeSample gaze_latest_sample(void);

// On-device Vision face-print enrollment & matching (saved locally as NSKeyedArchiver blob).
int gaze_load_faceprints(const char *path, double match_threshold);
int gaze_enrolled_count(void);
int gaze_enroll_face_begin(int target_samples);
int gaze_enroll_face_status(int *collected_out);
int gaze_enroll_face_save(const char *path, bool append_mode);

#endif
