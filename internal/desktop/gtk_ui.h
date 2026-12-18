#ifndef MEGAVOLT_GTK_UI_H
#define MEGAVOLT_GTK_UI_H

#include <stdint.h>

#define MV_BTN_PAUSE  (1 << 0)
#define MV_BTN_RESUME (1 << 1)
#define MV_BTN_RETRY  (1 << 2)
#define MV_BTN_OPEN   (1 << 3)
#define MV_BTN_COPY   (1 << 4)
#define MV_BTN_REMOVE (1 << 5)

int  mv_run_app(const char *title);
void mv_quit(void);
void mv_request_refresh(void);
void mv_show_toast(const char *msg);

/* Main-thread only helpers invoked inside goRenderMainUI / goShowSettings */
void mv_ui_update_header(
    const char *speed,
    const char *ip,
    const char *dl_dir,
    int quota_active,
    const char *quota_msg,
    int c_all,
    int c_active,
    int c_paused,
    int c_done,
    int c_fail);

void mv_ui_list_begin(void);
void mv_ui_list_upsert_row(
    const char *id,
    const char *name,
    const char *dest,
    const char *status,
    const char *badge,
    const char *workers,
    double progress,
    const char *stats_left,
    const char *stats_right,
    const char *err_msg,
    const char *url,
    int btn_mask);
void mv_ui_list_end(int total_count, int visible_count);

/* Thread-safe modal helpers (dispatched via g_idle_add where needed) */
void mv_show_add_dialog(const char *default_dest);
void mv_add_dialog_done(const char *err_msg, int close_dlg);

void mv_show_password_dialog(const char *label_text, const char *err_msg);
void mv_close_password_dialog(void);

void mv_folder_dialog_begin(const char *title);
void mv_folder_dialog_add_file(int idx, const char *rel_path, const char *size_text, int64_t size_bytes);
void mv_folder_dialog_present(void);

void mv_show_settings_dialog(
    const char *dl_dir,
    int max_concurrent,
    int workers_per_dl,
    int chunk_mib,
    double speed_mb,
    int verify_mac,
    const char *current_ip,
    int auto_resume_ip,
    int ip_interval,
    const char *quota_cmd,
    int desktop_notify);
void mv_settings_set_ip(const char *ip);
void mv_settings_done(const char *err_msg, int close_dlg);

#endif
