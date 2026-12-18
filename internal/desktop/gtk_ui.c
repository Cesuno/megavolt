//go:build linux && cgo

#include <gtk/gtk.h>
#include <glib.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "gtk_ui.h"

/* Go callbacks exported by app_linux.go */
extern void goRenderMainUI(void);
extern void goSetFilter(int idx);
extern void goSetSearch(const char *q);
extern void goActionAddLinks(void);
extern void goActionResumeAll(void);
extern void goActionPauseAll(void);
extern void goActionClearDone(void);
extern void goActionSettings(void);
extern void goActionCheckIP(void);
extern void goActionSetDefaultDir(const char *path);
extern void goCardAction(const char *id, const char *act);
extern void goAddDialogSubmit(const char *urls, const char *pw, const char *dest, int preview_folder);
extern void goPasswordSubmit(const char *pw);
extern void goFolderSelectionConfirm(const char *csv_indices);
extern void goSettingsRefreshIP(void);
extern void goSettingsTestNotify(void);
extern void goSettingsSave(
    const char *dl_dir,
    int max_conc,
    int workers,
    int chunk_mib,
    double speed_mb,
    int verify_mac,
    int auto_resume_ip,
    int ip_interval,
    const char *quota_cmd,
    int desktop_notify);

static const char *mv_css =
    "window.mv-root, window.mv-modal {\n"
    "  background-color: #14161b;\n"
    "  color: #e6ebf4;\n"
    "  font-size: 13.5px;\n"
    "}\n"
    ".topbar, .dl-card, .empty-card {\n"
    "  background-color: #1b1e26;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 10px;\n"
    "}\n"
    ".topbar {\n"
    "  padding: 10px 14px;\n"
    "}\n"
    ".dl-card {\n"
    "  padding: 12px 14px;\n"
    "}\n"
    ".empty-card {\n"
    "  padding: 32px 28px;\n"
    "}\n"
    ".brand-name {\n"
    "  font-weight: 700;\n"
    "  font-size: 17px;\n"
    "  color: #e6ebf4;\n"
    "}\n"
    ".brand-icon {\n"
    "  color: #f59e0b;\n"
    "}\n"
    ".muted {\n"
    "  color: #98a2b3;\n"
    "  font-size: 12.5px;\n"
    "}\n"
    ".dl-name {\n"
    "  font-weight: 600;\n"
    "  font-size: 14px;\n"
    "  color: #e6ebf4;\n"
    "}\n"
    ".dl-stats {\n"
    "  font-family: monospace;\n"
    "  font-size: 12px;\n"
    "  color: #98a2b3;\n"
    "}\n"
    ".dl-pct {\n"
    "  font-family: monospace;\n"
    "  font-weight: 700;\n"
    "  font-size: 12px;\n"
    "  color: #e6ebf4;\n"
    "}\n"
    ".speed-badge {\n"
    "  background-color: rgba(59, 130, 246, 0.18);\n"
    "  color: #7db4ff;\n"
    "  border: 1px solid rgba(59, 130, 246, 0.35);\n"
    "  border-radius: 999px;\n"
    "  padding: 3px 10px;\n"
    "  font-family: monospace;\n"
    "  font-size: 12px;\n"
    "}\n"
    "button.mv-btn {\n"
    "  background-image: none;\n"
    "  background-color: #222631;\n"
    "  color: #e6ebf4;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 8px;\n"
    "  padding: 6px 12px;\n"
    "  font-weight: 500;\n"
    "  min-height: 30px;\n"
    "}\n"
    "button.mv-btn:hover {\n"
    "  background-color: #272c39;\n"
    "  border-color: #3a4154;\n"
    "}\n"
    "button.mv-btn-sm {\n"
    "  padding: 4px 10px;\n"
    "  font-size: 12px;\n"
    "  min-height: 26px;\n"
    "}\n"
    "button.btn-primary {\n"
    "  background-image: none;\n"
    "  background-color: #3b82f6;\n"
    "  border-color: #3b82f6;\n"
    "  color: #ffffff;\n"
    "}\n"
    "button.btn-primary:hover {\n"
    "  background-color: #2563eb;\n"
    "  border-color: #2563eb;\n"
    "}\n"
    "button.btn-amber {\n"
    "  background-image: none;\n"
    "  background-color: rgba(245, 158, 11, 0.22);\n"
    "  border-color: rgba(245, 158, 11, 0.5);\n"
    "  color: #fde68a;\n"
    "}\n"
    "button.btn-amber:hover {\n"
    "  background-color: rgba(245, 158, 11, 0.32);\n"
    "}\n"
    "button.btn-danger {\n"
    "  background-image: none;\n"
    "  background-color: #222631;\n"
    "  border-color: rgba(239, 68, 68, 0.35);\n"
    "  color: #fca5a5;\n"
    "}\n"
    "button.btn-danger:hover {\n"
    "  background-color: rgba(239, 68, 68, 0.16);\n"
    "}\n"
    "button.pill {\n"
    "  background-image: none;\n"
    "  background-color: #222631;\n"
    "  color: #e6ebf4;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 999px;\n"
    "  padding: 4px 12px;\n"
    "  font-size: 12px;\n"
    "  min-height: 26px;\n"
    "}\n"
    "button.pill:hover {\n"
    "  background-color: #272c39;\n"
    "  border-color: #3a4154;\n"
    "}\n"
    "button.pill-warn {\n"
    "  border-color: rgba(245, 158, 11, 0.55);\n"
    "  background-color: rgba(245, 158, 11, 0.14);\n"
    "  color: #fcd34d;\n"
    "}\n"
    "button.tab-btn {\n"
    "  background-image: none;\n"
    "  background-color: #1b1e26;\n"
    "  color: #98a2b3;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 8px;\n"
    "  padding: 5px 11px;\n"
    "  font-size: 12.5px;\n"
    "  min-height: 28px;\n"
    "}\n"
    "button.tab-btn:hover {\n"
    "  color: #e6ebf4;\n"
    "  border-color: #3a4154;\n"
    "}\n"
    "button.tab-btn.active {\n"
    "  background-color: #222631;\n"
    "  color: #e6ebf4;\n"
    "  border-color: #3b82f6;\n"
    "}\n"
    ".quota-banner {\n"
    "  background-image: linear-gradient(90deg, rgba(245, 158, 11, 0.18), rgba(245, 158, 11, 0.08));\n"
    "  border: 1px solid rgba(245, 158, 11, 0.5);\n"
    "  border-radius: 10px;\n"
    "  padding: 10px 14px;\n"
    "}\n"
    ".quota-title {\n"
    "  color: #fcd34d;\n"
    "  font-weight: 700;\n"
    "  font-size: 14px;\n"
    "}\n"
    ".quota-msg {\n"
    "  color: #fde68a;\n"
    "  font-size: 13px;\n"
    "}\n"
    ".badge {\n"
    "  font-size: 11px;\n"
    "  font-weight: 700;\n"
    "  padding: 2px 8px;\n"
    "  border-radius: 999px;\n"
    "  border: 1px solid transparent;\n"
    "}\n"
    ".badge-downloading { background-color: rgba(59, 130, 246, 0.16); color: #7db4ff; border-color: rgba(59, 130, 246, 0.35); }\n"
    ".badge-queued      { background-color: rgba(148, 163, 184, 0.14); color: #cbd5e1; border-color: rgba(148, 163, 184, 0.3); }\n"
    ".badge-resolving   { background-color: rgba(168, 85, 247, 0.18); color: #d8b4fe; border-color: rgba(168, 85, 247, 0.35); }\n"
    ".badge-verifying   { background-color: rgba(6, 182, 212, 0.18); color: #67e8f9; border-color: rgba(6, 182, 212, 0.35); }\n"
    ".badge-paused      { background-color: rgba(148, 163, 184, 0.14); color: #e2e8f0; border-color: rgba(148, 163, 184, 0.3); }\n"
    ".badge-quota_wait  { background-color: rgba(245, 158, 11, 0.2); color: #fcd34d; border-color: rgba(245, 158, 11, 0.45); }\n"
    ".badge-completed   { background-color: rgba(34, 197, 94, 0.18); color: #86efac; border-color: rgba(34, 197, 94, 0.38); }\n"
    ".badge-error, .badge-canceled { background-color: rgba(239, 68, 68, 0.18); color: #fca5a5; border-color: rgba(239, 68, 68, 0.4); }\n"
    "progressbar trough, progressbar > trough {\n"
    "  background-color: #222631;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 999px;\n"
    "  min-height: 7px;\n"
    "}\n"
    "progressbar progress, progressbar > trough > progress {\n"
    "  background-image: linear-gradient(90deg, #2563eb, #60a5fa);\n"
    "  border-radius: 999px;\n"
    "  min-height: 7px;\n"
    "}\n"
    "progressbar.done progress, progressbar.done > trough > progress {\n"
    "  background-image: linear-gradient(90deg, #16a34a, #4ade80);\n"
    "}\n"
    "progressbar.quota progress, progressbar.quota > trough > progress {\n"
    "  background-image: linear-gradient(90deg, #d97706, #fbbf24);\n"
    "}\n"
    ".dl-error, .form-error {\n"
    "  color: #fca5a5;\n"
    "  background-color: rgba(239, 68, 68, 0.12);\n"
    "  border: 1px solid rgba(239, 68, 68, 0.35);\n"
    "  border-radius: 6px;\n"
    "  padding: 6px 10px;\n"
    "  font-size: 12.5px;\n"
    "}\n"
    "entry, textview, spinbutton {\n"
    "  background-color: #14161b;\n"
    "  color: #e6ebf4;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 8px;\n"
    "}\n"
    "entry:focus-within, textview:focus-within, spinbutton:focus-within {\n"
    "  border-color: #3b82f6;\n"
    "}\n"
    ".scroll-box {\n"
    "  background-color: #14161b;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 8px;\n"
    "}\n"
    "textview text {\n"
    "  background-color: #14161b;\n"
    "  color: #e6ebf4;\n"
    "}\n"
    ".ip-box {\n"
    "  background-color: #14161b;\n"
    "  border: 1px solid #2c3140;\n"
    "  border-radius: 8px;\n"
    "  padding: 10px 12px;\n"
    "}\n"
    ".toast-box {\n"
    "  background-color: #222631;\n"
    "  border: 1px solid #3a4154;\n"
    "  color: #e6ebf4;\n"
    "  border-radius: 8px;\n"
    "  padding: 10px 14px;\n"
    "  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.5);\n"
    "}\n"
    "scrollbar slider {\n"
    "  background-color: #3a4154;\n"
    "  border-radius: 999px;\n"
    "  min-width: 6px;\n"
    "  min-height: 24px;\n"
    "}\n"
    "scrollbar slider:hover {\n"
    "  background-color: #4e566d;\n"
    "}\n";

typedef struct {
    char *id;
    char *url;
    GtkWidget *card;
    GtkWidget *name_lbl;
    GtkWidget *badge_lbl;
    GtkWidget *workers_lbl;
    GtkWidget *dest_lbl;
    GtkWidget *progress;
    GtkWidget *pct_lbl;
    GtkWidget *transferred_lbl;
    GtkWidget *speed_lbl;
    GtkWidget *err_lbl;
    GtkWidget *btn_pause;
    GtkWidget *btn_resume;
    GtkWidget *btn_retry;
    GtkWidget *btn_open;
    GtkWidget *btn_copy;
    GtkWidget *btn_remove;

    char *prev_name;
    char *prev_status;
    char *prev_badge;
    char *prev_workers;
    char *prev_dest;
    int prev_progress_milli;
    char *prev_stats_left;
    char *prev_stats_right;
    char *prev_err;
    int prev_btn_mask;
    uint64_t gen;
} mv_row_t;

typedef struct {
    int idx;
    char *rel_path;
    int64_t size_bytes;
    GtkWidget *row_box;
    GtkWidget *check;
} mv_folder_item_t;

static GtkApplication *g_app = NULL;
static GtkWindow *g_win = NULL;
static char *g_app_title = NULL;
static gint g_refresh_queued = 0;

/* Header & Main View widgets */
static GtkWidget *g_speed_lbl = NULL;
static GtkWidget *g_ip_pill = NULL;
static GtkWidget *g_folder_pill = NULL;
static GtkWidget *g_folder_pill_lbl = NULL;
static GtkWidget *g_quota_banner = NULL;
static GtkWidget *g_quota_msg_lbl = NULL;
static GtkWidget *g_tab_btns[5] = {NULL, NULL, NULL, NULL, NULL};
static GtkWidget *g_search_entry = NULL;
static GtkWidget *g_stack = NULL;
static GtkWidget *g_list_box = NULL;
static GtkWidget *g_toast_revealer = NULL;
static GtkWidget *g_toast_lbl = NULL;
static guint g_toast_timer = 0;
static int g_active_filter = 0;

/* Header dirty caches */
static char *g_prev_speed = NULL;
static char *g_prev_ip = NULL;
static char *g_prev_dl_dir = NULL;
static int g_prev_quota = -1;
static char *g_prev_quota_msg = NULL;
static int g_prev_counts[5] = {-1, -1, -1, -1, -1};

/* Keyed row table */
static GHashTable *g_rows = NULL;
static uint64_t g_list_gen = 0;
static GtkWidget *g_last_card = NULL;

/* Add Links modal */
static GtkWidget *g_add_dlg = NULL;
static GtkTextBuffer *g_add_urls_buf = NULL;
static GtkWidget *g_add_pw_entry = NULL;
static GtkWidget *g_add_dest_entry = NULL;
static GtkWidget *g_add_preview_cb = NULL;
static GtkWidget *g_add_err_lbl = NULL;
static GtkWidget *g_add_submit_btn = NULL;

/* Password modal */
static GtkWidget *g_pw_dlg = NULL;
static GtkWidget *g_pw_title_lbl = NULL;
static GtkWidget *g_pw_entry = NULL;
static GtkWidget *g_pw_err_lbl = NULL;
static GtkWidget *g_pw_submit_btn = NULL;

/* Folder picker modal */
static GtkWidget *g_folder_dlg = NULL;
static GtkWidget *g_folder_list_box = NULL;
static GtkWidget *g_folder_search_entry = NULL;
static GtkWidget *g_folder_summary_lbl = NULL;
static GtkWidget *g_folder_confirm_btn = NULL;
static GPtrArray *g_folder_items = NULL;

/* Settings modal */
static GtkWidget *g_settings_dlg = NULL;
static GtkWidget *g_set_dir_entry = NULL;
static GtkWidget *g_set_max_conc = NULL;
static GtkWidget *g_set_workers = NULL;
static GtkWidget *g_set_chunk_mib = NULL;
static GtkWidget *g_set_speed_mb = NULL;
static GtkWidget *g_set_verify_mac = NULL;
static GtkWidget *g_set_ip_lbl = NULL;
static GtkWidget *g_set_auto_ip = NULL;
static GtkWidget *g_set_ip_interval = NULL;
static GtkWidget *g_set_quota_cmd = NULL;
static GtkWidget *g_set_notify = NULL;
static GtkWidget *g_set_err_lbl = NULL;
static GtkWidget *g_set_save_btn = NULL;

static void mv_set_str(char **dst, const char *val) {
    g_free(*dst);
    *dst = g_strdup(val ? val : "");
}

static gboolean mv_str_diff(const char *a, const char *b) {
    return g_strcmp0(a ? a : "", b ? b : "") != 0;
}

static void mv_row_free(gpointer ptr) {
    mv_row_t *r = (mv_row_t *)ptr;
    if (!r) return;
    g_free(r->id);
    g_free(r->url);
    g_free(r->prev_name);
    g_free(r->prev_status);
    g_free(r->prev_badge);
    g_free(r->prev_workers);
    g_free(r->prev_dest);
    g_free(r->prev_stats_left);
    g_free(r->prev_stats_right);
    g_free(r->prev_err);
    g_free(r);
}

static void mv_folder_item_free(gpointer ptr) {
    mv_folder_item_t *it = (mv_folder_item_t *)ptr;
    if (!it) return;
    g_free(it->rel_path);
    g_free(it);
}

static gboolean on_dialog_key_press(GtkEventControllerKey *ctrl, guint keyval, guint keycode, GdkModifierType state, gpointer user_data) {
    (void)ctrl;
    (void)keycode;
    (void)state;
    if (keyval == GDK_KEY_Escape) {
        gtk_window_close(GTK_WINDOW(user_data));
        return TRUE;
    }
    return FALSE;
}

static void attach_escape_close(GtkWidget *win) {
    GtkEventController *ctrl = gtk_event_controller_key_new();
    g_signal_connect(ctrl, "key-pressed", G_CALLBACK(on_dialog_key_press), win);
    gtk_widget_add_controller(win, ctrl);
}

static GtkWidget *make_btn(const char *label, const char *extra_css, gboolean small) {
    GtkWidget *btn = gtk_button_new_with_label(label);
    gtk_widget_add_css_class(btn, "mv-btn");
    if (small) gtk_widget_add_css_class(btn, "mv-btn-sm");
    if (extra_css && extra_css[0]) gtk_widget_add_css_class(btn, extra_css);
    return btn;
}

/* ---------------- Toast ---------------- */

static gboolean hide_toast_cb(gpointer user_data) {
    (void)user_data;
    g_toast_timer = 0;
    if (g_toast_revealer) {
        gtk_revealer_set_reveal_child(GTK_REVEALER(g_toast_revealer), FALSE);
    }
    return G_SOURCE_REMOVE;
}

static gboolean show_toast_idle(gpointer user_data) {
    char *msg = (char *)user_data;
    if (g_toast_revealer && g_toast_lbl && msg) {
        gtk_label_set_text(GTK_LABEL(g_toast_lbl), msg);
        gtk_revealer_set_reveal_child(GTK_REVEALER(g_toast_revealer), TRUE);
        if (g_toast_timer != 0) {
            g_source_remove(g_toast_timer);
        }
        g_toast_timer = g_timeout_add(3600, hide_toast_cb, NULL);
    }
    g_free(msg);
    return G_SOURCE_REMOVE;
}

void mv_show_toast(const char *msg) {
    g_idle_add(show_toast_idle, g_strdup(msg ? msg : ""));
}

/* ---------------- Refresh Coalescing ---------------- */

static gboolean on_refresh_idle(gpointer user_data) {
    (void)user_data;
    g_atomic_int_set(&g_refresh_queued, 0);
    if (g_win) {
        goRenderMainUI();
    }
    return G_SOURCE_REMOVE;
}

void mv_request_refresh(void) {
    if (g_atomic_int_compare_and_exchange(&g_refresh_queued, 0, 1)) {
        g_idle_add(on_refresh_idle, NULL);
    }
}

/* ---------------- Folder Chooser Helper ---------------- */

typedef struct {
    GtkEntry *target_entry;
    gboolean set_default_dir;
} mv_dir_pick_t;

static void on_dir_pick_done(GObject *source, GAsyncResult *res, gpointer user_data) {
    mv_dir_pick_t *ctx = (mv_dir_pick_t *)user_data;
    GtkFileDialog *dlg = GTK_FILE_DIALOG(source);
    GError *err = NULL;
    GFile *file = gtk_file_dialog_select_folder_finish(dlg, res, &err);
    if (file) {
        char *path = g_file_get_path(file);
        if (path && path[0]) {
            if (ctx->target_entry && GTK_IS_EDITABLE(ctx->target_entry)) {
                gtk_editable_set_text(GTK_EDITABLE(ctx->target_entry), path);
            }
            if (ctx->set_default_dir) {
                goActionSetDefaultDir(path);
            }
        }
        g_free(path);
        g_object_unref(file);
    }
    if (err) {
        g_error_free(err);
    }
    g_free(ctx);
    g_object_unref(dlg);
}

static void open_dir_chooser(GtkWindow *parent, const char *title, const char *initial_dir, GtkEntry *target_entry, gboolean set_default_dir) {
    GtkFileDialog *dlg = gtk_file_dialog_new();
    gtk_file_dialog_set_title(dlg, title ? title : "Select Download Folder");
    gtk_file_dialog_set_modal(dlg, TRUE);
    if (initial_dir && initial_dir[0]) {
        GFile *f = g_file_new_for_path(initial_dir);
        gtk_file_dialog_set_initial_folder(dlg, f);
        g_object_unref(f);
    }
    mv_dir_pick_t *ctx = g_new0(mv_dir_pick_t, 1);
    ctx->target_entry = target_entry;
    ctx->set_default_dir = set_default_dir;
    gtk_file_dialog_select_folder(dlg, parent ? parent : g_win, NULL, on_dir_pick_done, ctx);
}

/* ---------------- Header & List Updating ---------------- */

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
    int c_fail)
{
    if (!g_win) return;

    if (mv_str_diff(g_prev_speed, speed)) {
        mv_set_str(&g_prev_speed, speed);
        gtk_label_set_text(GTK_LABEL(g_speed_lbl), g_prev_speed);
    }

    if (mv_str_diff(g_prev_ip, ip)) {
        mv_set_str(&g_prev_ip, ip);
        gtk_button_set_label(GTK_BUTTON(g_ip_pill), g_prev_ip);
    }

    if (mv_str_diff(g_prev_dl_dir, dl_dir)) {
        mv_set_str(&g_prev_dl_dir, dl_dir);
        gtk_label_set_text(GTK_LABEL(g_folder_pill_lbl), g_prev_dl_dir);
        char *tip = g_strdup_printf("Default download folder: %s (click to change)", g_prev_dl_dir);
        gtk_widget_set_tooltip_text(g_folder_pill, tip);
        g_free(tip);
    }

    if (g_prev_quota != quota_active) {
        g_prev_quota = quota_active;
        gtk_widget_set_visible(g_quota_banner, quota_active != 0);
        if (quota_active) {
            gtk_widget_add_css_class(g_ip_pill, "pill-warn");
        } else {
            gtk_widget_remove_css_class(g_ip_pill, "pill-warn");
        }
    }

    if (quota_active && mv_str_diff(g_prev_quota_msg, quota_msg)) {
        mv_set_str(&g_prev_quota_msg, quota_msg);
        gtk_label_set_text(GTK_LABEL(g_quota_msg_lbl), g_prev_quota_msg);
    }

    const int counts[5] = {c_all, c_active, c_paused, c_done, c_fail};
    const char *names[5] = {"All", "Active", "Paused / Quota", "Completed", "Failed"};
    for (int i = 0; i < 5; i++) {
        if (g_prev_counts[i] != counts[i]) {
            g_prev_counts[i] = counts[i];
            char *lbl = g_strdup_printf("%s  %d", names[i], counts[i]);
            gtk_button_set_label(GTK_BUTTON(g_tab_btns[i]), lbl);
            g_free(lbl);
        }
    }
}

typedef struct {
    mv_row_t *row;
    const char *act;
} mv_card_click_t;

static void on_row_action_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    mv_card_click_t *c = (mv_card_click_t *)user_data;
    if (!c || !c->row || !c->row->id) return;
    if (g_strcmp0(c->act, "copy") == 0) {
        if (c->row->url && c->row->url[0] && g_win) {
            GdkDisplay *disp = gtk_widget_get_display(GTK_WIDGET(g_win));
            if (disp) {
                GdkClipboard *cb = gdk_display_get_clipboard(disp);
                gdk_clipboard_set_text(cb, c->row->url);
                mv_show_toast("Download link copied to clipboard");
            }
        }
        return;
    }
    goCardAction(c->row->id, c->act);
}

static void attach_card_btn(GtkWidget *box, GtkWidget **out_btn, const char *label, const char *extra_css, mv_row_t *row, const char *act) {
    GtkWidget *b = make_btn(label, extra_css, TRUE);
    mv_card_click_t *ctx = g_new0(mv_card_click_t, 1);
    ctx->row = row;
    ctx->act = act;
    g_signal_connect_data(b, "clicked", G_CALLBACK(on_row_action_clicked), ctx, (GClosureNotify)g_free, 0);
    gtk_box_append(GTK_BOX(box), b);
    *out_btn = b;
}

static mv_row_t *create_row(const char *id) {
    mv_row_t *r = g_new0(mv_row_t, 1);
    r->id = g_strdup(id);
    r->prev_progress_milli = -1;
    r->prev_btn_mask = -1;

    r->card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
    gtk_widget_add_css_class(r->card, "dl-card");

    GtkWidget *top = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 12);
    GtkWidget *title_col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 4);
    gtk_widget_set_hexpand(title_col, TRUE);

    r->name_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->name_lbl, "dl-name");
    gtk_label_set_xalign(GTK_LABEL(r->name_lbl), 0.0f);
    gtk_label_set_ellipsize(GTK_LABEL(r->name_lbl), PANGO_ELLIPSIZE_END);
    gtk_widget_set_hexpand(r->name_lbl, TRUE);

    GtkWidget *meta = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    r->badge_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->badge_lbl, "badge");

    r->workers_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->workers_lbl, "muted");
    gtk_widget_set_visible(r->workers_lbl, FALSE);

    r->dest_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->dest_lbl, "muted");
    gtk_label_set_xalign(GTK_LABEL(r->dest_lbl), 0.0f);
    gtk_label_set_ellipsize(GTK_LABEL(r->dest_lbl), PANGO_ELLIPSIZE_MIDDLE);
    gtk_widget_set_hexpand(r->dest_lbl, TRUE);

    gtk_box_append(GTK_BOX(meta), r->badge_lbl);
    gtk_box_append(GTK_BOX(meta), r->workers_lbl);
    gtk_box_append(GTK_BOX(meta), r->dest_lbl);

    gtk_box_append(GTK_BOX(title_col), r->name_lbl);
    gtk_box_append(GTK_BOX(title_col), meta);

    GtkWidget *actions = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_widget_set_valign(actions, GTK_ALIGN_START);
    attach_card_btn(actions, &r->btn_pause,  "Pause",       NULL,          r, "pause");
    attach_card_btn(actions, &r->btn_resume, "Resume",      "btn-primary", r, "resume");
    attach_card_btn(actions, &r->btn_retry,  "Retry",       "btn-primary", r, "retry");
    attach_card_btn(actions, &r->btn_open,   "Open Folder", NULL,          r, "open");
    attach_card_btn(actions, &r->btn_copy,   "Copy Link",   NULL,          r, "copy");
    attach_card_btn(actions, &r->btn_remove, "Remove",      "btn-danger",  r, "remove");

    gtk_box_append(GTK_BOX(top), title_col);
    gtk_box_append(GTK_BOX(top), actions);

    r->progress = gtk_progress_bar_new();
    gtk_widget_set_hexpand(r->progress, TRUE);

    GtkWidget *stats = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    GtkWidget *left_stats = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    r->pct_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->pct_lbl, "dl-pct");
    r->transferred_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->transferred_lbl, "dl-stats");
    gtk_box_append(GTK_BOX(left_stats), r->pct_lbl);
    gtk_box_append(GTK_BOX(left_stats), r->transferred_lbl);

    r->speed_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->speed_lbl, "dl-stats");
    gtk_widget_set_hexpand(r->speed_lbl, TRUE);
    gtk_label_set_xalign(GTK_LABEL(r->speed_lbl), 1.0f);

    gtk_box_append(GTK_BOX(stats), left_stats);
    gtk_box_append(GTK_BOX(stats), r->speed_lbl);

    r->err_lbl = gtk_label_new("");
    gtk_widget_add_css_class(r->err_lbl, "dl-error");
    gtk_label_set_xalign(GTK_LABEL(r->err_lbl), 0.0f);
    gtk_label_set_wrap(GTK_LABEL(r->err_lbl), TRUE);
    gtk_label_set_wrap_mode(GTK_LABEL(r->err_lbl), PANGO_WRAP_WORD_CHAR);
    gtk_widget_set_visible(r->err_lbl, FALSE);

    gtk_box_append(GTK_BOX(r->card), top);
    gtk_box_append(GTK_BOX(r->card), r->progress);
    gtk_box_append(GTK_BOX(r->card), stats);
    gtk_box_append(GTK_BOX(r->card), r->err_lbl);

    return r;
}

void mv_ui_list_begin(void) {
    g_list_gen++;
    g_last_card = NULL;
}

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
    int btn_mask)
{
    if (!g_list_box || !g_rows || !id) return;

    mv_row_t *r = g_hash_table_lookup(g_rows, id);
    gboolean is_new = FALSE;
    if (!r) {
        r = create_row(id);
        g_hash_table_insert(g_rows, g_strdup(id), r);
        is_new = TRUE;
    }
    r->gen = g_list_gen;
    if (mv_str_diff(r->url, url)) {
        mv_set_str(&r->url, url);
    }

    if (mv_str_diff(r->prev_name, name)) {
        mv_set_str(&r->prev_name, name);
        gtk_label_set_text(GTK_LABEL(r->name_lbl), r->prev_name);
        gtk_widget_set_tooltip_text(r->name_lbl, r->prev_name);
    }

    if (mv_str_diff(r->prev_dest, dest)) {
        mv_set_str(&r->prev_dest, dest);
        gtk_label_set_text(GTK_LABEL(r->dest_lbl), r->prev_dest);
        gtk_widget_set_tooltip_text(r->dest_lbl, r->prev_dest);
    }

    if (mv_str_diff(r->prev_status, status)) {
        if (r->prev_status && r->prev_status[0]) {
            char *old_cls = g_strdup_printf("badge-%s", r->prev_status);
            gtk_widget_remove_css_class(r->badge_lbl, old_cls);
            g_free(old_cls);
        }
        mv_set_str(&r->prev_status, status);
        if (r->prev_status[0]) {
            char *new_cls = g_strdup_printf("badge-%s", r->prev_status);
            gtk_widget_add_css_class(r->badge_lbl, new_cls);
            g_free(new_cls);
        }
        gtk_widget_remove_css_class(r->progress, "done");
        gtk_widget_remove_css_class(r->progress, "quota");
        if (g_strcmp0(r->prev_status, "completed") == 0) {
            gtk_widget_add_css_class(r->progress, "done");
        } else if (g_strcmp0(r->prev_status, "quota_wait") == 0) {
            gtk_widget_add_css_class(r->progress, "quota");
        }
    }

    if (mv_str_diff(r->prev_badge, badge)) {
        mv_set_str(&r->prev_badge, badge);
        gtk_label_set_text(GTK_LABEL(r->badge_lbl), r->prev_badge);
    }

    if (mv_str_diff(r->prev_workers, workers)) {
        mv_set_str(&r->prev_workers, workers);
        gtk_label_set_text(GTK_LABEL(r->workers_lbl), r->prev_workers);
        gtk_widget_set_visible(r->workers_lbl, r->prev_workers[0] != '\0');
    }

    double clamped = progress < 0.0 ? 0.0 : (progress > 1.0 ? 1.0 : progress);
    int milli = (int)(clamped * 1000.0 + 0.5);
    if (r->prev_progress_milli != milli) {
        r->prev_progress_milli = milli;
        gtk_progress_bar_set_fraction(GTK_PROGRESS_BAR(r->progress), clamped);
        char num_buf[32];
        char pct_buf[36];
        g_ascii_formatd(num_buf, sizeof(num_buf), "%.1f", clamped * 100.0);
        g_snprintf(pct_buf, sizeof(pct_buf), "%s%%", num_buf);
        gtk_label_set_text(GTK_LABEL(r->pct_lbl), pct_buf);
    }

    if (mv_str_diff(r->prev_stats_left, stats_left)) {
        mv_set_str(&r->prev_stats_left, stats_left);
        char *txt = g_strdup_printf("— %s", r->prev_stats_left);
        gtk_label_set_text(GTK_LABEL(r->transferred_lbl), txt);
        g_free(txt);
    }

    if (mv_str_diff(r->prev_stats_right, stats_right)) {
        mv_set_str(&r->prev_stats_right, stats_right);
        gtk_label_set_text(GTK_LABEL(r->speed_lbl), r->prev_stats_right);
    }

    if (mv_str_diff(r->prev_err, err_msg)) {
        mv_set_str(&r->prev_err, err_msg);
        gtk_label_set_text(GTK_LABEL(r->err_lbl), r->prev_err);
        gtk_widget_set_visible(r->err_lbl, r->prev_err[0] != '\0');
    }

    if (r->prev_btn_mask != btn_mask) {
        r->prev_btn_mask = btn_mask;
        gtk_widget_set_visible(r->btn_pause,  (btn_mask & MV_BTN_PAUSE)  != 0);
        gtk_widget_set_visible(r->btn_resume, (btn_mask & MV_BTN_RESUME) != 0);
        gtk_widget_set_visible(r->btn_retry,  (btn_mask & MV_BTN_RETRY)  != 0);
        gtk_widget_set_visible(r->btn_open,   (btn_mask & MV_BTN_OPEN)   != 0);
        gtk_widget_set_visible(r->btn_copy,   (btn_mask & MV_BTN_COPY)   != 0);
        gtk_widget_set_visible(r->btn_remove, (btn_mask & MV_BTN_REMOVE) != 0);
    }

    if (is_new) {
        gtk_box_insert_child_after(GTK_BOX(g_list_box), r->card, g_last_card);
    } else if (gtk_widget_get_prev_sibling(r->card) != g_last_card) {
        gtk_box_reorder_child_after(GTK_BOX(g_list_box), r->card, g_last_card);
    }
    g_last_card = r->card;
}

void mv_ui_list_end(int total_count, int visible_count) {
    if (g_rows && g_list_box) {
        GHashTableIter it;
        gpointer k, v;
        g_hash_table_iter_init(&it, g_rows);
        while (g_hash_table_iter_next(&it, &k, &v)) {
            mv_row_t *r = (mv_row_t *)v;
            if (r->gen != g_list_gen) {
                gtk_box_remove(GTK_BOX(g_list_box), r->card);
                g_hash_table_iter_remove(&it);
            }
        }
    }
    if (g_stack) {
        if (total_count == 0) {
            gtk_stack_set_visible_child_name(GTK_STACK(g_stack), "empty");
        } else if (visible_count == 0) {
            gtk_stack_set_visible_child_name(GTK_STACK(g_stack), "no-match");
        } else {
            gtk_stack_set_visible_child_name(GTK_STACK(g_stack), "list");
        }
    }
}

/* ---------------- Add Links Modal ---------------- */

static void on_add_dlg_destroy(GtkWidget *w, gpointer user_data) {
    (void)w;
    (void)user_data;
    g_add_dlg = NULL;
    g_add_urls_buf = NULL;
    g_add_pw_entry = NULL;
    g_add_dest_entry = NULL;
    g_add_preview_cb = NULL;
    g_add_err_lbl = NULL;
    g_add_submit_btn = NULL;
}

static void on_add_browse_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    const char *init = g_add_dest_entry ? gtk_editable_get_text(GTK_EDITABLE(g_add_dest_entry)) : "";
    open_dir_chooser(GTK_WINDOW(g_add_dlg), "Select Destination Folder", init, GTK_ENTRY(g_add_dest_entry), FALSE);
}

static void on_add_cancel_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (g_add_dlg) gtk_window_close(GTK_WINDOW(g_add_dlg));
}

static void on_add_submit_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (!g_add_dlg || !g_add_urls_buf) return;

    GtkTextIter start, end;
    gtk_text_buffer_get_bounds(g_add_urls_buf, &start, &end);
    char *urls = gtk_text_buffer_get_text(g_add_urls_buf, &start, &end, FALSE);
    const char *pw = gtk_editable_get_text(GTK_EDITABLE(g_add_pw_entry));
    const char *dest = gtk_editable_get_text(GTK_EDITABLE(g_add_dest_entry));
    int preview = gtk_check_button_get_active(GTK_CHECK_BUTTON(g_add_preview_cb)) ? 1 : 0;

    if (g_add_err_lbl) gtk_widget_set_visible(g_add_err_lbl, FALSE);
    if (g_add_submit_btn) {
        gtk_widget_set_sensitive(g_add_submit_btn, FALSE);
        gtk_button_set_label(GTK_BUTTON(g_add_submit_btn), "Inspecting…");
    }

    goAddDialogSubmit(urls ? urls : "", pw ? pw : "", dest ? dest : "", preview);
    g_free(urls);
}

typedef struct {
    char *default_dest;
} mv_add_open_t;

static gboolean show_add_dialog_idle(gpointer user_data) {
    mv_add_open_t *req = (mv_add_open_t *)user_data;
    if (!g_win) {
        g_free(req->default_dest);
        g_free(req);
        return G_SOURCE_REMOVE;
    }

    if (g_add_dlg) {
        if (req->default_dest && g_add_dest_entry) {
            gtk_editable_set_text(GTK_EDITABLE(g_add_dest_entry), req->default_dest);
        }
        gtk_window_present(GTK_WINDOW(g_add_dlg));
        g_free(req->default_dest);
        g_free(req);
        return G_SOURCE_REMOVE;
    }

    GtkWidget *dlg = gtk_window_new();
    g_add_dlg = dlg;
    gtk_widget_add_css_class(dlg, "mv-modal");
    gtk_window_set_title(GTK_WINDOW(dlg), "Add Download Links");
    gtk_window_set_default_size(GTK_WINDOW(dlg), 640, 460);
    gtk_window_set_transient_for(GTK_WINDOW(dlg), g_win);
    gtk_window_set_modal(GTK_WINDOW(dlg), TRUE);
    gtk_window_set_destroy_with_parent(GTK_WINDOW(dlg), TRUE);
    attach_escape_close(dlg);
    g_signal_connect(dlg, "destroy", G_CALLBACK(on_add_dlg_destroy), NULL);

    GtkWidget *root = gtk_box_new(GTK_ORIENTATION_VERTICAL, 12);
    gtk_widget_set_margin_top(root, 16);
    gtk_widget_set_margin_bottom(root, 16);
    gtk_widget_set_margin_start(root, 16);
    gtk_widget_set_margin_end(root, 16);

    GtkWidget *lbl_urls = gtk_label_new("MEGA / #P! / MegaCrypter URLs (one per line)");
    gtk_widget_add_css_class(lbl_urls, "muted");
    gtk_label_set_xalign(GTK_LABEL(lbl_urls), 0.0f);

    GtkWidget *sw = gtk_scrolled_window_new();
    gtk_widget_add_css_class(sw, "scroll-box");
    gtk_widget_set_vexpand(sw, TRUE);
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(sw), GTK_POLICY_AUTOMATIC, GTK_POLICY_AUTOMATIC);

    GtkWidget *tv = gtk_text_view_new();
    gtk_text_view_set_wrap_mode(GTK_TEXT_VIEW(tv), GTK_WRAP_WORD_CHAR);
    gtk_text_view_set_left_margin(GTK_TEXT_VIEW(tv), 10);
    gtk_text_view_set_right_margin(GTK_TEXT_VIEW(tv), 10);
    gtk_text_view_set_top_margin(GTK_TEXT_VIEW(tv), 8);
    gtk_text_view_set_bottom_margin(GTK_TEXT_VIEW(tv), 8);
    g_add_urls_buf = gtk_text_view_get_buffer(GTK_TEXT_VIEW(tv));
    gtk_scrolled_window_set_child(GTK_SCROLLED_WINDOW(sw), tv);

    GtkWidget *grid = gtk_grid_new();
    gtk_grid_set_column_spacing(GTK_GRID(grid), 12);
    gtk_grid_set_row_spacing(GTK_GRID(grid), 6);
    gtk_grid_set_column_homogeneous(GTK_GRID(grid), TRUE);

    GtkWidget *lbl_pw = gtk_label_new("Password (optional, for #P! / MegaCrypter)");
    gtk_widget_add_css_class(lbl_pw, "muted");
    gtk_label_set_xalign(GTK_LABEL(lbl_pw), 0.0f);

    GtkWidget *lbl_dest = gtk_label_new("Destination Folder");
    gtk_widget_add_css_class(lbl_dest, "muted");
    gtk_label_set_xalign(GTK_LABEL(lbl_dest), 0.0f);

    g_add_pw_entry = gtk_password_entry_new();
    gtk_password_entry_set_show_peek_icon(GTK_PASSWORD_ENTRY(g_add_pw_entry), TRUE);
    g_object_set(g_add_pw_entry, "placeholder-text", "Leave blank to prompt if needed", NULL);

    GtkWidget *dest_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    g_add_dest_entry = gtk_entry_new();
    gtk_widget_set_hexpand(g_add_dest_entry, TRUE);
    gtk_editable_set_text(GTK_EDITABLE(g_add_dest_entry), req->default_dest ? req->default_dest : "");
    GtkWidget *browse_btn = make_btn("Browse…", NULL, FALSE);
    g_signal_connect(browse_btn, "clicked", G_CALLBACK(on_add_browse_clicked), NULL);
    gtk_box_append(GTK_BOX(dest_row), g_add_dest_entry);
    gtk_box_append(GTK_BOX(dest_row), browse_btn);

    gtk_grid_attach(GTK_GRID(grid), lbl_pw, 0, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(grid), lbl_dest, 1, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(grid), g_add_pw_entry, 0, 1, 1, 1);
    gtk_grid_attach(GTK_GRID(grid), dest_row, 1, 1, 1, 1);

    g_add_preview_cb = gtk_check_button_new_with_label("Preview and choose files for folder links before starting");
    gtk_check_button_set_active(GTK_CHECK_BUTTON(g_add_preview_cb), TRUE);

    g_add_err_lbl = gtk_label_new("");
    gtk_widget_add_css_class(g_add_err_lbl, "form-error");
    gtk_label_set_xalign(GTK_LABEL(g_add_err_lbl), 0.0f);
    gtk_label_set_wrap(GTK_LABEL(g_add_err_lbl), TRUE);
    gtk_widget_set_visible(g_add_err_lbl, FALSE);

    GtkWidget *footer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_widget_set_halign(footer, GTK_ALIGN_END);
    GtkWidget *cancel_btn = make_btn("Cancel", NULL, FALSE);
    g_signal_connect(cancel_btn, "clicked", G_CALLBACK(on_add_cancel_clicked), NULL);
    g_add_submit_btn = make_btn("Inspect & Add", "btn-primary", FALSE);
    g_signal_connect(g_add_submit_btn, "clicked", G_CALLBACK(on_add_submit_clicked), NULL);
    gtk_box_append(GTK_BOX(footer), cancel_btn);
    gtk_box_append(GTK_BOX(footer), g_add_submit_btn);

    gtk_box_append(GTK_BOX(root), lbl_urls);
    gtk_box_append(GTK_BOX(root), sw);
    gtk_box_append(GTK_BOX(root), grid);
    gtk_box_append(GTK_BOX(root), g_add_preview_cb);
    gtk_box_append(GTK_BOX(root), g_add_err_lbl);
    gtk_box_append(GTK_BOX(root), footer);

    gtk_window_set_child(GTK_WINDOW(dlg), root);
    gtk_window_present(GTK_WINDOW(dlg));
    gtk_widget_grab_focus(tv);

    g_free(req->default_dest);
    g_free(req);
    return G_SOURCE_REMOVE;
}

void mv_show_add_dialog(const char *default_dest) {
    mv_add_open_t *req = g_new0(mv_add_open_t, 1);
    req->default_dest = g_strdup(default_dest ? default_dest : "");
    g_idle_add(show_add_dialog_idle, req);
}

typedef struct {
    char *err_msg;
    int close_dlg;
} mv_dlg_done_t;

static gboolean add_dialog_done_idle(gpointer user_data) {
    mv_dlg_done_t *d = (mv_dlg_done_t *)user_data;
    if (g_add_dlg) {
        if (g_add_submit_btn) {
            gtk_widget_set_sensitive(g_add_submit_btn, TRUE);
            gtk_button_set_label(GTK_BUTTON(g_add_submit_btn), "Inspect & Add");
        }
        if (d->err_msg && d->err_msg[0] && g_add_err_lbl) {
            gtk_label_set_text(GTK_LABEL(g_add_err_lbl), d->err_msg);
            gtk_widget_set_visible(g_add_err_lbl, TRUE);
        } else if (d->close_dlg) {
            gtk_window_close(GTK_WINDOW(g_add_dlg));
        }
    }
    g_free(d->err_msg);
    g_free(d);
    return G_SOURCE_REMOVE;
}

void mv_add_dialog_done(const char *err_msg, int close_dlg) {
    mv_dlg_done_t *d = g_new0(mv_dlg_done_t, 1);
    d->err_msg = g_strdup(err_msg ? err_msg : "");
    d->close_dlg = close_dlg;
    g_idle_add(add_dialog_done_idle, d);
}

/* ---------------- Password Modal ---------------- */

static void on_pw_dlg_destroy(GtkWidget *w, gpointer user_data) {
    (void)w;
    (void)user_data;
    g_pw_dlg = NULL;
    g_pw_title_lbl = NULL;
    g_pw_entry = NULL;
    g_pw_err_lbl = NULL;
    g_pw_submit_btn = NULL;
}

static void on_pw_cancel_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (g_pw_dlg) gtk_window_close(GTK_WINDOW(g_pw_dlg));
}

static void trigger_pw_submit(void) {
    if (!g_pw_dlg || !g_pw_entry) return;
    const char *pw = gtk_editable_get_text(GTK_EDITABLE(g_pw_entry));
    if (!pw || !pw[0]) return;
    if (g_pw_submit_btn) gtk_widget_set_sensitive(g_pw_submit_btn, FALSE);
    if (g_pw_err_lbl) gtk_widget_set_visible(g_pw_err_lbl, FALSE);
    goPasswordSubmit(pw);
}

static void on_pw_submit_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    trigger_pw_submit();
}

static void on_pw_entry_activate(GtkPasswordEntry *entry, gpointer user_data) {
    (void)entry;
    (void)user_data;
    trigger_pw_submit();
}

typedef struct {
    char *label_text;
    char *err_msg;
} mv_pw_open_t;

static gboolean show_pw_dialog_idle(gpointer user_data) {
    mv_pw_open_t *req = (mv_pw_open_t *)user_data;
    if (!g_win) {
        g_free(req->label_text);
        g_free(req->err_msg);
        g_free(req);
        return G_SOURCE_REMOVE;
    }

    if (g_pw_dlg) {
        if (g_pw_title_lbl) gtk_label_set_text(GTK_LABEL(g_pw_title_lbl), req->label_text);
        if (g_pw_entry) gtk_editable_set_text(GTK_EDITABLE(g_pw_entry), "");
        if (g_pw_submit_btn) gtk_widget_set_sensitive(g_pw_submit_btn, TRUE);
        if (g_pw_err_lbl) {
            gtk_label_set_text(GTK_LABEL(g_pw_err_lbl), req->err_msg);
            gtk_widget_set_visible(g_pw_err_lbl, req->err_msg[0] != '\0');
        }
        gtk_window_present(GTK_WINDOW(g_pw_dlg));
        if (g_pw_entry) gtk_widget_grab_focus(g_pw_entry);
        g_free(req->label_text);
        g_free(req->err_msg);
        g_free(req);
        return G_SOURCE_REMOVE;
    }

    GtkWidget *dlg = gtk_window_new();
    g_pw_dlg = dlg;
    gtk_widget_add_css_class(dlg, "mv-modal");
    gtk_window_set_title(GTK_WINDOW(dlg), "Password Required");
    gtk_window_set_default_size(GTK_WINDOW(dlg), 440, 210);
    gtk_window_set_transient_for(GTK_WINDOW(dlg), g_add_dlg ? GTK_WINDOW(g_add_dlg) : g_win);
    gtk_window_set_modal(GTK_WINDOW(dlg), TRUE);
    gtk_window_set_destroy_with_parent(GTK_WINDOW(dlg), TRUE);
    attach_escape_close(dlg);
    g_signal_connect(dlg, "destroy", G_CALLBACK(on_pw_dlg_destroy), NULL);

    GtkWidget *root = gtk_box_new(GTK_ORIENTATION_VERTICAL, 12);
    gtk_widget_set_margin_top(root, 16);
    gtk_widget_set_margin_bottom(root, 16);
    gtk_widget_set_margin_start(root, 16);
    gtk_widget_set_margin_end(root, 16);

    g_pw_title_lbl = gtk_label_new(req->label_text);
    gtk_widget_add_css_class(g_pw_title_lbl, "muted");
    gtk_label_set_xalign(GTK_LABEL(g_pw_title_lbl), 0.0f);
    gtk_label_set_wrap(GTK_LABEL(g_pw_title_lbl), TRUE);

    g_pw_entry = gtk_password_entry_new();
    gtk_password_entry_set_show_peek_icon(GTK_PASSWORD_ENTRY(g_pw_entry), TRUE);
    g_signal_connect(g_pw_entry, "activate", G_CALLBACK(on_pw_entry_activate), NULL);

    g_pw_err_lbl = gtk_label_new(req->err_msg);
    gtk_widget_add_css_class(g_pw_err_lbl, "form-error");
    gtk_label_set_xalign(GTK_LABEL(g_pw_err_lbl), 0.0f);
    gtk_label_set_wrap(GTK_LABEL(g_pw_err_lbl), TRUE);
    gtk_widget_set_visible(g_pw_err_lbl, req->err_msg[0] != '\0');

    GtkWidget *footer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_widget_set_halign(footer, GTK_ALIGN_END);
    GtkWidget *cancel_btn = make_btn("Cancel", NULL, FALSE);
    g_signal_connect(cancel_btn, "clicked", G_CALLBACK(on_pw_cancel_clicked), NULL);
    g_pw_submit_btn = make_btn("Unlock & Continue", "btn-primary", FALSE);
    g_signal_connect(g_pw_submit_btn, "clicked", G_CALLBACK(on_pw_submit_clicked), NULL);
    gtk_box_append(GTK_BOX(footer), cancel_btn);
    gtk_box_append(GTK_BOX(footer), g_pw_submit_btn);

    gtk_box_append(GTK_BOX(root), g_pw_title_lbl);
    gtk_box_append(GTK_BOX(root), g_pw_entry);
    gtk_box_append(GTK_BOX(root), g_pw_err_lbl);
    gtk_box_append(GTK_BOX(root), footer);

    gtk_window_set_child(GTK_WINDOW(dlg), root);
    gtk_window_present(GTK_WINDOW(dlg));
    gtk_widget_grab_focus(g_pw_entry);

    g_free(req->label_text);
    g_free(req->err_msg);
    g_free(req);
    return G_SOURCE_REMOVE;
}

void mv_show_password_dialog(const char *label_text, const char *err_msg) {
    mv_pw_open_t *req = g_new0(mv_pw_open_t, 1);
    req->label_text = g_strdup(label_text ? label_text : "Enter password:");
    req->err_msg = g_strdup(err_msg ? err_msg : "");
    g_idle_add(show_pw_dialog_idle, req);
}

static gboolean close_pw_dialog_idle(gpointer user_data) {
    (void)user_data;
    if (g_pw_dlg) gtk_window_close(GTK_WINDOW(g_pw_dlg));
    return G_SOURCE_REMOVE;
}

void mv_close_password_dialog(void) {
    g_idle_add(close_pw_dialog_idle, NULL);
}

/* ---------------- Folder Picker Modal ---------------- */

static void update_folder_summary(void) {
    if (!g_folder_items || !g_folder_summary_lbl || !g_folder_confirm_btn) return;
    guint count = 0;
    int64_t total_bytes = 0;
    for (guint i = 0; i < g_folder_items->len; i++) {
        mv_folder_item_t *it = g_ptr_array_index(g_folder_items, i);
        if (it->check && gtk_check_button_get_active(GTK_CHECK_BUTTON(it->check))) {
            count++;
            total_bytes += it->size_bytes;
        }
    }
    char *sz = g_format_size_full((guint64)(total_bytes > 0 ? total_bytes : 0), G_FORMAT_SIZE_IEC_UNITS);
    char *sum = g_strdup_printf("%u file(s) selected (%s)", count, sz);
    gtk_label_set_text(GTK_LABEL(g_folder_summary_lbl), sum);
    gtk_widget_set_sensitive(g_folder_confirm_btn, count > 0);
    g_free(sz);
    g_free(sum);
}

static void on_folder_dlg_destroy(GtkWidget *w, gpointer user_data) {
    (void)w;
    (void)user_data;
    g_folder_dlg = NULL;
    g_folder_list_box = NULL;
    g_folder_search_entry = NULL;
    g_folder_summary_lbl = NULL;
    g_folder_confirm_btn = NULL;
    if (g_folder_items) {
        g_ptr_array_free(g_folder_items, TRUE);
        g_folder_items = NULL;
    }
}

static void on_folder_cb_toggled(GtkCheckButton *cb, gpointer user_data) {
    (void)cb;
    (void)user_data;
    update_folder_summary();
}

static void on_folder_search_changed(GtkSearchEntry *entry, gpointer user_data) {
    (void)user_data;
    if (!g_folder_items) return;
    const char *raw = gtk_editable_get_text(GTK_EDITABLE(entry));
    char *q = g_utf8_strdown(raw ? raw : "", -1);
    g_strstrip(q);
    for (guint i = 0; i < g_folder_items->len; i++) {
        mv_folder_item_t *it = g_ptr_array_index(g_folder_items, i);
        if (!it->row_box) continue;
        if (q[0] == '\0') {
            gtk_widget_set_visible(it->row_box, TRUE);
        } else {
            char *low = g_utf8_strdown(it->rel_path ? it->rel_path : "", -1);
            gboolean vis = (strstr(low, q) != NULL);
            gtk_widget_set_visible(it->row_box, vis);
            g_free(low);
        }
    }
    g_free(q);
}

static void set_visible_folder_checks(gboolean active) {
    if (!g_folder_items) return;
    for (guint i = 0; i < g_folder_items->len; i++) {
        mv_folder_item_t *it = g_ptr_array_index(g_folder_items, i);
        if (it->row_box && gtk_widget_get_visible(it->row_box) && it->check) {
            gtk_check_button_set_active(GTK_CHECK_BUTTON(it->check), active);
        }
    }
    update_folder_summary();
}

static void on_folder_all_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    set_visible_folder_checks(TRUE);
}

static void on_folder_none_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    set_visible_folder_checks(FALSE);
}

static void on_folder_cancel_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (g_folder_dlg) gtk_window_close(GTK_WINDOW(g_folder_dlg));
}

static void on_folder_confirm_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (!g_folder_items) return;
    GString *csv = g_string_new("");
    for (guint i = 0; i < g_folder_items->len; i++) {
        mv_folder_item_t *it = g_ptr_array_index(g_folder_items, i);
        if (it->check && gtk_check_button_get_active(GTK_CHECK_BUTTON(it->check))) {
            if (csv->len > 0) g_string_append_c(csv, ',');
            g_string_append_printf(csv, "%d", it->idx);
        }
    }
    if (csv->len > 0) {
        goFolderSelectionConfirm(csv->str);
    }
    g_string_free(csv, TRUE);
    if (g_folder_dlg) gtk_window_close(GTK_WINDOW(g_folder_dlg));
}

static gboolean folder_dialog_begin_idle(gpointer user_data) {
    char *title = (char *)user_data;
    if (g_folder_dlg) {
        gtk_window_close(GTK_WINDOW(g_folder_dlg));
    }
    if (!g_win) {
        g_free(title);
        return G_SOURCE_REMOVE;
    }

    g_folder_items = g_ptr_array_new_with_free_func(mv_folder_item_free);

    GtkWidget *dlg = gtk_window_new();
    g_folder_dlg = dlg;
    gtk_widget_add_css_class(dlg, "mv-modal");
    gtk_window_set_title(GTK_WINDOW(dlg), (title && title[0]) ? title : "Select Files to Download");
    gtk_window_set_default_size(GTK_WINDOW(dlg), 700, 520);
    gtk_window_set_transient_for(GTK_WINDOW(dlg), g_win);
    gtk_window_set_modal(GTK_WINDOW(dlg), TRUE);
    gtk_window_set_destroy_with_parent(GTK_WINDOW(dlg), TRUE);
    attach_escape_close(dlg);
    g_signal_connect(dlg, "destroy", G_CALLBACK(on_folder_dlg_destroy), NULL);

    GtkWidget *root = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_widget_set_margin_top(root, 16);
    gtk_widget_set_margin_bottom(root, 16);
    gtk_widget_set_margin_start(root, 16);
    gtk_widget_set_margin_end(root, 16);

    GtkWidget *bar = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    g_folder_search_entry = gtk_search_entry_new();
    gtk_widget_set_hexpand(g_folder_search_entry, TRUE);
    g_object_set(g_folder_search_entry, "placeholder-text", "Filter files inside folder…", NULL);
    g_signal_connect(g_folder_search_entry, "search-changed", G_CALLBACK(on_folder_search_changed), NULL);

    GtkWidget *btn_all = make_btn("Select All", NULL, TRUE);
    GtkWidget *btn_none = make_btn("Select None", NULL, TRUE);
    g_signal_connect(btn_all, "clicked", G_CALLBACK(on_folder_all_clicked), NULL);
    g_signal_connect(btn_none, "clicked", G_CALLBACK(on_folder_none_clicked), NULL);
    gtk_box_append(GTK_BOX(bar), g_folder_search_entry);
    gtk_box_append(GTK_BOX(bar), btn_all);
    gtk_box_append(GTK_BOX(bar), btn_none);

    GtkWidget *sw = gtk_scrolled_window_new();
    gtk_widget_add_css_class(sw, "scroll-box");
    gtk_widget_set_vexpand(sw, TRUE);
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(sw), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    g_folder_list_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_widget_set_margin_top(g_folder_list_box, 6);
    gtk_widget_set_margin_bottom(g_folder_list_box, 6);
    gtk_widget_set_margin_start(g_folder_list_box, 8);
    gtk_widget_set_margin_end(g_folder_list_box, 8);
    gtk_scrolled_window_set_child(GTK_SCROLLED_WINDOW(sw), g_folder_list_box);

    GtkWidget *footer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    g_folder_summary_lbl = gtk_label_new("0 file(s) selected");
    gtk_widget_add_css_class(g_folder_summary_lbl, "muted");
    gtk_widget_set_hexpand(g_folder_summary_lbl, TRUE);
    gtk_label_set_xalign(GTK_LABEL(g_folder_summary_lbl), 0.0f);

    GtkWidget *cancel_btn = make_btn("Cancel", NULL, FALSE);
    g_signal_connect(cancel_btn, "clicked", G_CALLBACK(on_folder_cancel_clicked), NULL);
    g_folder_confirm_btn = make_btn("Download Selected", "btn-primary", FALSE);
    g_signal_connect(g_folder_confirm_btn, "clicked", G_CALLBACK(on_folder_confirm_clicked), NULL);
    gtk_box_append(GTK_BOX(footer), g_folder_summary_lbl);
    gtk_box_append(GTK_BOX(footer), cancel_btn);
    gtk_box_append(GTK_BOX(footer), g_folder_confirm_btn);

    gtk_box_append(GTK_BOX(root), bar);
    gtk_box_append(GTK_BOX(root), sw);
    gtk_box_append(GTK_BOX(root), footer);
    gtk_window_set_child(GTK_WINDOW(dlg), root);

    g_free(title);
    return G_SOURCE_REMOVE;
}

void mv_folder_dialog_begin(const char *title) {
    g_idle_add(folder_dialog_begin_idle, g_strdup(title ? title : "Select Files to Download"));
}

typedef struct {
    int idx;
    char *rel_path;
    char *size_text;
    int64_t size_bytes;
} mv_folder_add_t;

static gboolean folder_dialog_add_idle(gpointer user_data) {
    mv_folder_add_t *a = (mv_folder_add_t *)user_data;
    if (g_folder_dlg && g_folder_list_box && g_folder_items) {
        GtkWidget *row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
        gtk_widget_set_margin_top(row, 3);
        gtk_widget_set_margin_bottom(row, 3);

        GtkWidget *cb = gtk_check_button_new();
        gtk_check_button_set_active(GTK_CHECK_BUTTON(cb), TRUE);
        g_signal_connect(cb, "toggled", G_CALLBACK(on_folder_cb_toggled), NULL);

        GtkWidget *path_lbl = gtk_label_new(a->rel_path);
        gtk_label_set_xalign(GTK_LABEL(path_lbl), 0.0f);
        gtk_label_set_ellipsize(GTK_LABEL(path_lbl), PANGO_ELLIPSIZE_MIDDLE);
        gtk_widget_set_hexpand(path_lbl, TRUE);
        gtk_widget_set_tooltip_text(path_lbl, a->rel_path);

        GtkWidget *sz_lbl = gtk_label_new(a->size_text);
        gtk_widget_add_css_class(sz_lbl, "muted");

        gtk_box_append(GTK_BOX(row), cb);
        gtk_box_append(GTK_BOX(row), path_lbl);
        gtk_box_append(GTK_BOX(row), sz_lbl);
        gtk_box_append(GTK_BOX(g_folder_list_box), row);

        mv_folder_item_t *it = g_new0(mv_folder_item_t, 1);
        it->idx = a->idx;
        it->rel_path = g_strdup(a->rel_path);
        it->size_bytes = a->size_bytes;
        it->row_box = row;
        it->check = cb;
        g_ptr_array_add(g_folder_items, it);
    }
    g_free(a->rel_path);
    g_free(a->size_text);
    g_free(a);
    return G_SOURCE_REMOVE;
}

void mv_folder_dialog_add_file(int idx, const char *rel_path, const char *size_text, int64_t size_bytes) {
    mv_folder_add_t *a = g_new0(mv_folder_add_t, 1);
    a->idx = idx;
    a->rel_path = g_strdup(rel_path ? rel_path : "");
    a->size_text = g_strdup(size_text ? size_text : "");
    a->size_bytes = size_bytes;
    g_idle_add(folder_dialog_add_idle, a);
}

static gboolean folder_dialog_present_idle(gpointer user_data) {
    (void)user_data;
    if (g_folder_dlg) {
        update_folder_summary();
        gtk_window_present(GTK_WINDOW(g_folder_dlg));
    }
    return G_SOURCE_REMOVE;
}

void mv_folder_dialog_present(void) {
    g_idle_add(folder_dialog_present_idle, NULL);
}

/* ---------------- Settings Modal (General + Quota & VPN) ---------------- */

static void on_settings_dlg_destroy(GtkWidget *w, gpointer user_data) {
    (void)w;
    (void)user_data;
    g_settings_dlg = NULL;
    g_set_dir_entry = NULL;
    g_set_max_conc = NULL;
    g_set_workers = NULL;
    g_set_chunk_mib = NULL;
    g_set_speed_mb = NULL;
    g_set_verify_mac = NULL;
    g_set_ip_lbl = NULL;
    g_set_auto_ip = NULL;
    g_set_ip_interval = NULL;
    g_set_quota_cmd = NULL;
    g_set_notify = NULL;
    g_set_err_lbl = NULL;
    g_set_save_btn = NULL;
}

static void on_set_browse_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    const char *init = g_set_dir_entry ? gtk_editable_get_text(GTK_EDITABLE(g_set_dir_entry)) : "";
    open_dir_chooser(GTK_WINDOW(g_settings_dlg), "Select Default Download Folder", init, GTK_ENTRY(g_set_dir_entry), FALSE);
}

static void on_set_refresh_ip_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    goSettingsRefreshIP();
}

static void on_set_test_notify_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    goSettingsTestNotify();
}

static void on_set_cancel_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (g_settings_dlg) gtk_window_close(GTK_WINDOW(g_settings_dlg));
}

static void on_set_save_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (!g_settings_dlg) return;
    if (g_set_err_lbl) gtk_widget_set_visible(g_set_err_lbl, FALSE);
    if (g_set_save_btn) gtk_widget_set_sensitive(g_set_save_btn, FALSE);

    const char *dl_dir = gtk_editable_get_text(GTK_EDITABLE(g_set_dir_entry));
    int max_conc = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(g_set_max_conc));
    int workers = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(g_set_workers));
    int chunk_mib = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(g_set_chunk_mib));
    double speed_mb = gtk_spin_button_get_value(GTK_SPIN_BUTTON(g_set_speed_mb));
    int verify_mac = gtk_check_button_get_active(GTK_CHECK_BUTTON(g_set_verify_mac)) ? 1 : 0;
    int auto_ip = gtk_check_button_get_active(GTK_CHECK_BUTTON(g_set_auto_ip)) ? 1 : 0;
    int ip_int = gtk_spin_button_get_value_as_int(GTK_SPIN_BUTTON(g_set_ip_interval));
    const char *quota_cmd = gtk_editable_get_text(GTK_EDITABLE(g_set_quota_cmd));
    int notify = gtk_check_button_get_active(GTK_CHECK_BUTTON(g_set_notify)) ? 1 : 0;

    goSettingsSave(
        dl_dir ? dl_dir : "",
        max_conc,
        workers,
        chunk_mib,
        speed_mb,
        verify_mac,
        auto_ip,
        ip_int,
        quota_cmd ? quota_cmd : "",
        notify);
}

static GtkWidget *make_labeled_field(const char *label_text, GtkWidget *widget) {
    GtkWidget *col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 5);
    GtkWidget *lbl = gtk_label_new(label_text);
    gtk_widget_add_css_class(lbl, "muted");
    gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
    gtk_box_append(GTK_BOX(col), lbl);
    gtk_box_append(GTK_BOX(col), widget);
    return col;
}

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
    int desktop_notify)
{
    if (!g_win) return;

    if (g_settings_dlg) {
        gtk_editable_set_text(GTK_EDITABLE(g_set_dir_entry), dl_dir ? dl_dir : "");
        gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_max_conc), max_concurrent);
        gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_workers), workers_per_dl);
        gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_chunk_mib), chunk_mib);
        gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_speed_mb), speed_mb);
        gtk_check_button_set_active(GTK_CHECK_BUTTON(g_set_verify_mac), verify_mac != 0);
        gtk_label_set_text(GTK_LABEL(g_set_ip_lbl), (current_ip && current_ip[0]) ? current_ip : "unknown");
        gtk_check_button_set_active(GTK_CHECK_BUTTON(g_set_auto_ip), auto_resume_ip != 0);
        gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_ip_interval), ip_interval);
        gtk_editable_set_text(GTK_EDITABLE(g_set_quota_cmd), quota_cmd ? quota_cmd : "");
        gtk_check_button_set_active(GTK_CHECK_BUTTON(g_set_notify), desktop_notify != 0);
        gtk_widget_set_visible(g_set_err_lbl, FALSE);
        gtk_widget_set_sensitive(g_set_save_btn, TRUE);
        gtk_window_present(GTK_WINDOW(g_settings_dlg));
        return;
    }

    GtkWidget *dlg = gtk_window_new();
    g_settings_dlg = dlg;
    gtk_widget_add_css_class(dlg, "mv-modal");
    gtk_window_set_title(GTK_WINDOW(dlg), "Settings");
    gtk_window_set_default_size(GTK_WINDOW(dlg), 660, 490);
    gtk_window_set_transient_for(GTK_WINDOW(dlg), g_win);
    gtk_window_set_modal(GTK_WINDOW(dlg), TRUE);
    gtk_window_set_destroy_with_parent(GTK_WINDOW(dlg), TRUE);
    attach_escape_close(dlg);
    g_signal_connect(dlg, "destroy", G_CALLBACK(on_settings_dlg_destroy), NULL);

    GtkWidget *root = gtk_box_new(GTK_ORIENTATION_VERTICAL, 12);
    gtk_widget_set_margin_top(root, 16);
    gtk_widget_set_margin_bottom(root, 16);
    gtk_widget_set_margin_start(root, 16);
    gtk_widget_set_margin_end(root, 16);

    GtkWidget *stack = gtk_stack_new();
    gtk_widget_set_vexpand(stack, TRUE);
    gtk_stack_set_transition_type(GTK_STACK(stack), GTK_STACK_TRANSITION_TYPE_NONE);

    GtkWidget *switcher = gtk_stack_switcher_new();
    gtk_stack_switcher_set_stack(GTK_STACK_SWITCHER(switcher), GTK_STACK(stack));
    gtk_widget_set_halign(switcher, GTK_ALIGN_START);

    /* Tab 1: General */
    GtkWidget *gen_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 14);
    gtk_widget_set_margin_top(gen_box, 8);

    GtkWidget *dir_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    g_set_dir_entry = gtk_entry_new();
    gtk_widget_set_hexpand(g_set_dir_entry, TRUE);
    gtk_editable_set_text(GTK_EDITABLE(g_set_dir_entry), dl_dir ? dl_dir : "");
    GtkWidget *set_browse_btn = make_btn("Browse…", NULL, FALSE);
    g_signal_connect(set_browse_btn, "clicked", G_CALLBACK(on_set_browse_clicked), NULL);
    gtk_box_append(GTK_BOX(dir_row), g_set_dir_entry);
    gtk_box_append(GTK_BOX(dir_row), set_browse_btn);

    GtkWidget *gen_grid = gtk_grid_new();
    gtk_grid_set_column_spacing(GTK_GRID(gen_grid), 12);
    gtk_grid_set_row_spacing(GTK_GRID(gen_grid), 12);
    gtk_grid_set_column_homogeneous(GTK_GRID(gen_grid), TRUE);

    g_set_max_conc = gtk_spin_button_new_with_range(1, 10, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_max_conc), max_concurrent);

    g_set_workers = gtk_spin_button_new_with_range(1, 20, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_workers), workers_per_dl);

    g_set_chunk_mib = gtk_spin_button_new_with_range(1, 32, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_chunk_mib), chunk_mib);

    g_set_speed_mb = gtk_spin_button_new_with_range(0.0, 1000.0, 0.5);
    gtk_spin_button_set_digits(GTK_SPIN_BUTTON(g_set_speed_mb), 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_speed_mb), speed_mb);

    gtk_grid_attach(GTK_GRID(gen_grid), make_labeled_field("Max Concurrent Downloads", g_set_max_conc), 0, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(gen_grid), make_labeled_field("Connections per Download", g_set_workers), 1, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(gen_grid), make_labeled_field("Chunk Size (MiB)", g_set_chunk_mib), 0, 1, 1, 1);
    gtk_grid_attach(GTK_GRID(gen_grid), make_labeled_field("Speed Limit (MB/s, 0 = unlimited)", g_set_speed_mb), 1, 1, 1, 1);

    g_set_verify_mac = gtk_check_button_new_with_label("Verify MEGA CBC-MAC integrity after every download");
    gtk_check_button_set_active(GTK_CHECK_BUTTON(g_set_verify_mac), verify_mac != 0);

    gtk_box_append(GTK_BOX(gen_box), make_labeled_field("Default Download Folder", dir_row));
    gtk_box_append(GTK_BOX(gen_box), gen_grid);
    gtk_box_append(GTK_BOX(gen_box), g_set_verify_mac);

    /* Tab 2: Quota & VPN */
    GtkWidget *quota_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 14);
    gtk_widget_set_margin_top(quota_box, 8);

    GtkWidget *ip_box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    gtk_widget_add_css_class(ip_box, "ip-box");
    GtkWidget *ip_prefix = gtk_label_new("Current Public IP:");
    gtk_widget_add_css_class(ip_prefix, "muted");
    g_set_ip_lbl = gtk_label_new((current_ip && current_ip[0]) ? current_ip : "unknown");
    gtk_widget_add_css_class(g_set_ip_lbl, "dl-name");
    gtk_widget_set_hexpand(g_set_ip_lbl, TRUE);
    gtk_label_set_xalign(GTK_LABEL(g_set_ip_lbl), 0.0f);
    GtkWidget *refresh_ip_btn = make_btn("Refresh IP", NULL, TRUE);
    g_signal_connect(refresh_ip_btn, "clicked", G_CALLBACK(on_set_refresh_ip_clicked), NULL);
    gtk_box_append(GTK_BOX(ip_box), ip_prefix);
    gtk_box_append(GTK_BOX(ip_box), g_set_ip_lbl);
    gtk_box_append(GTK_BOX(ip_box), refresh_ip_btn);

    g_set_auto_ip = gtk_check_button_new_with_label("Automatically resume quota-paused downloads when VPN / public IP changes");
    gtk_check_button_set_active(GTK_CHECK_BUTTON(g_set_auto_ip), auto_resume_ip != 0);

    GtkWidget *q_grid = gtk_grid_new();
    gtk_grid_set_column_spacing(GTK_GRID(q_grid), 12);
    gtk_grid_set_column_homogeneous(GTK_GRID(q_grid), TRUE);

    g_set_ip_interval = gtk_spin_button_new_with_range(3, 300, 1);
    gtk_spin_button_set_value(GTK_SPIN_BUTTON(g_set_ip_interval), ip_interval);

    g_set_quota_cmd = gtk_entry_new();
    g_object_set(g_set_quota_cmd, "placeholder-text", "Leave blank for manual VPN switch", NULL);
    gtk_editable_set_text(GTK_EDITABLE(g_set_quota_cmd), quota_cmd ? quota_cmd : "");

    gtk_grid_attach(GTK_GRID(q_grid), make_labeled_field("IP Check Interval (seconds)", g_set_ip_interval), 0, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(q_grid), make_labeled_field("Optional Command on Quota (e.g. VPN rotate script)", g_set_quota_cmd), 1, 0, 1, 1);

    GtkWidget *notify_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    g_set_notify = gtk_check_button_new_with_label("Show OS desktop notifications (notify-send)");
    gtk_check_button_set_active(GTK_CHECK_BUTTON(g_set_notify), desktop_notify != 0);
    gtk_widget_set_hexpand(g_set_notify, TRUE);
    GtkWidget *test_notify_btn = make_btn("Test Notification", NULL, TRUE);
    g_signal_connect(test_notify_btn, "clicked", G_CALLBACK(on_set_test_notify_clicked), NULL);
    gtk_box_append(GTK_BOX(notify_row), g_set_notify);
    gtk_box_append(GTK_BOX(notify_row), test_notify_btn);

    gtk_box_append(GTK_BOX(quota_box), ip_box);
    gtk_box_append(GTK_BOX(quota_box), g_set_auto_ip);
    gtk_box_append(GTK_BOX(quota_box), q_grid);
    gtk_box_append(GTK_BOX(quota_box), notify_row);

    gtk_stack_add_titled(GTK_STACK(stack), gen_box, "general", "General");
    gtk_stack_add_titled(GTK_STACK(stack), quota_box, "quota", "Quota & VPN");

    g_set_err_lbl = gtk_label_new("");
    gtk_widget_add_css_class(g_set_err_lbl, "form-error");
    gtk_label_set_xalign(GTK_LABEL(g_set_err_lbl), 0.0f);
    gtk_label_set_wrap(GTK_LABEL(g_set_err_lbl), TRUE);
    gtk_widget_set_visible(g_set_err_lbl, FALSE);

    GtkWidget *footer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_widget_set_halign(footer, GTK_ALIGN_END);
    GtkWidget *cancel_btn = make_btn("Cancel", NULL, FALSE);
    g_signal_connect(cancel_btn, "clicked", G_CALLBACK(on_set_cancel_clicked), NULL);
    g_set_save_btn = make_btn("Save Settings", "btn-primary", FALSE);
    g_signal_connect(g_set_save_btn, "clicked", G_CALLBACK(on_set_save_clicked), NULL);
    gtk_box_append(GTK_BOX(footer), cancel_btn);
    gtk_box_append(GTK_BOX(footer), g_set_save_btn);

    gtk_box_append(GTK_BOX(root), switcher);
    gtk_box_append(GTK_BOX(root), stack);
    gtk_box_append(GTK_BOX(root), g_set_err_lbl);
    gtk_box_append(GTK_BOX(root), footer);

    gtk_window_set_child(GTK_WINDOW(dlg), root);
    gtk_window_present(GTK_WINDOW(dlg));
}

static gboolean settings_set_ip_idle(gpointer user_data) {
    char *ip = (char *)user_data;
    if (g_set_ip_lbl && ip) {
        gtk_label_set_text(GTK_LABEL(g_set_ip_lbl), ip[0] ? ip : "unavailable");
    }
    g_free(ip);
    return G_SOURCE_REMOVE;
}

void mv_settings_set_ip(const char *ip) {
    g_idle_add(settings_set_ip_idle, g_strdup(ip ? ip : ""));
}

static gboolean settings_done_idle(gpointer user_data) {
    mv_dlg_done_t *d = (mv_dlg_done_t *)user_data;
    if (g_settings_dlg) {
        if (g_set_save_btn) gtk_widget_set_sensitive(g_set_save_btn, TRUE);
        if (d->err_msg && d->err_msg[0] && g_set_err_lbl) {
            gtk_label_set_text(GTK_LABEL(g_set_err_lbl), d->err_msg);
            gtk_widget_set_visible(g_set_err_lbl, TRUE);
        } else if (d->close_dlg) {
            gtk_window_close(GTK_WINDOW(g_settings_dlg));
        }
    }
    g_free(d->err_msg);
    g_free(d);
    return G_SOURCE_REMOVE;
}

void mv_settings_done(const char *err_msg, int close_dlg) {
    mv_dlg_done_t *d = g_new0(mv_dlg_done_t, 1);
    d->err_msg = g_strdup(err_msg ? err_msg : "");
    d->close_dlg = close_dlg;
    g_idle_add(settings_done_idle, d);
}

/* ---------------- Main Window & App Lifecycle ---------------- */

static void on_tab_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    int idx = GPOINTER_TO_INT(user_data);
    g_active_filter = idx;
    for (int i = 0; i < 5; i++) {
        if (!g_tab_btns[i]) continue;
        if (i == idx) gtk_widget_add_css_class(g_tab_btns[i], "active");
        else gtk_widget_remove_css_class(g_tab_btns[i], "active");
    }
    goSetFilter(idx);
}

static void on_search_changed(GtkSearchEntry *entry, gpointer user_data) {
    (void)user_data;
    const char *q = gtk_editable_get_text(GTK_EDITABLE(entry));
    goSetSearch(q ? q : "");
}

static void on_reset_filter_clicked(GtkButton *btn, gpointer user_data) {
    (void)btn;
    (void)user_data;
    if (g_search_entry) {
        gtk_editable_set_text(GTK_EDITABLE(g_search_entry), "");
    }
    on_tab_clicked(NULL, GINT_TO_POINTER(0));
}

static void on_add_links_clicked(GtkButton *b, gpointer d) { (void)b; (void)d; goActionAddLinks(); }
static void on_resume_all_clicked(GtkButton *b, gpointer d) { (void)b; (void)d; goActionResumeAll(); }
static void on_pause_all_clicked(GtkButton *b, gpointer d) { (void)b; (void)d; goActionPauseAll(); }
static void on_clear_done_clicked(GtkButton *b, gpointer d) { (void)b; (void)d; goActionClearDone(); }
static void on_settings_clicked(GtkButton *b, gpointer d) { (void)b; (void)d; goActionSettings(); }
static void on_check_ip_clicked(GtkButton *b, gpointer d) { (void)b; (void)d; goActionCheckIP(); }

static void on_folder_pill_clicked(GtkButton *b, gpointer d) {
    (void)b;
    (void)d;
    open_dir_chooser(g_win, "Select Default Download Folder", g_prev_dl_dir ? g_prev_dl_dir : "", NULL, TRUE);
}

static gboolean on_main_key_press(GtkEventControllerKey *ctrl, guint keyval, guint keycode, GdkModifierType state, gpointer user_data) {
    (void)ctrl;
    (void)keycode;
    (void)user_data;
    if ((state & GDK_CONTROL_MASK) && (keyval == GDK_KEY_n || keyval == GDK_KEY_N)) {
        goActionAddLinks();
        return TRUE;
    }
    return FALSE;
}

static void on_activate(GtkApplication *app, gpointer user_data) {
    (void)user_data;

    GtkSettings *gtk_settings = gtk_settings_get_default();
    if (gtk_settings) {
        if (g_object_class_find_property(G_OBJECT_GET_CLASS(gtk_settings), "gtk-interface-color-scheme")) {
            g_object_set(gtk_settings, "gtk-interface-color-scheme", 2, NULL); /* GTK_INTERFACE_COLOR_SCHEME_DARK */
        } else {
            g_object_set(gtk_settings, "gtk-application-prefer-dark-theme", TRUE, NULL);
        }
    }

    GdkDisplay *disp = gdk_display_get_default();
    if (disp) {
        GtkCssProvider *prov = gtk_css_provider_new();
        gtk_css_provider_load_from_string(prov, mv_css);
        gtk_style_context_add_provider_for_display(disp, GTK_STYLE_PROVIDER(prov), GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
        g_object_unref(prov);
    }

    g_rows = g_hash_table_new_full(g_str_hash, g_str_equal, g_free, mv_row_free);

    g_win = GTK_WINDOW(gtk_application_window_new(app));
    gtk_widget_add_css_class(GTK_WIDGET(g_win), "mv-root");
    gtk_window_set_title(g_win, g_app_title ? g_app_title : "megavolt");
    gtk_window_set_default_size(g_win, 1120, 740);

    GtkEventController *key_ctrl = gtk_event_controller_key_new();
    g_signal_connect(key_ctrl, "key-pressed", G_CALLBACK(on_main_key_press), NULL);
    gtk_widget_add_controller(GTK_WIDGET(g_win), key_ctrl);

    GtkWidget *overlay = gtk_overlay_new();
    GtkWidget *shell = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_widget_set_margin_top(shell, 12);
    gtk_widget_set_margin_bottom(shell, 12);
    gtk_widget_set_margin_start(shell, 16);
    gtk_widget_set_margin_end(shell, 16);

    /* Row 1: Top Header Bar */
    GtkWidget *topbar = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    gtk_widget_add_css_class(topbar, "topbar");

    GtkWidget *brand_icon = gtk_image_new_from_icon_name("network-transmit-receive-symbolic");
    gtk_image_set_pixel_size(GTK_IMAGE(brand_icon), 18);
    gtk_widget_add_css_class(brand_icon, "brand-icon");

    GtkWidget *brand_lbl = gtk_label_new("megavolt");
    gtk_widget_add_css_class(brand_lbl, "brand-name");

    g_speed_lbl = gtk_label_new("↓ 0 B/s");
    gtk_widget_add_css_class(g_speed_lbl, "speed-badge");

    GtkWidget *top_spacer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_hexpand(top_spacer, TRUE);

    GtkWidget *btn_add = make_btn("+ Add Links", "btn-primary", FALSE);
    GtkWidget *btn_res_all = make_btn("Resume All", NULL, FALSE);
    GtkWidget *btn_pause_all = make_btn("Pause All", NULL, FALSE);
    GtkWidget *btn_clear_done = make_btn("Clear Done", NULL, FALSE);
    GtkWidget *btn_settings = make_btn("Settings", NULL, FALSE);

    g_signal_connect(btn_add, "clicked", G_CALLBACK(on_add_links_clicked), NULL);
    g_signal_connect(btn_res_all, "clicked", G_CALLBACK(on_resume_all_clicked), NULL);
    g_signal_connect(btn_pause_all, "clicked", G_CALLBACK(on_pause_all_clicked), NULL);
    g_signal_connect(btn_clear_done, "clicked", G_CALLBACK(on_clear_done_clicked), NULL);
    g_signal_connect(btn_settings, "clicked", G_CALLBACK(on_settings_clicked), NULL);

    gtk_box_append(GTK_BOX(topbar), brand_icon);
    gtk_box_append(GTK_BOX(topbar), brand_lbl);
    gtk_box_append(GTK_BOX(topbar), g_speed_lbl);
    gtk_box_append(GTK_BOX(topbar), top_spacer);
    gtk_box_append(GTK_BOX(topbar), btn_add);
    gtk_box_append(GTK_BOX(topbar), btn_res_all);
    gtk_box_append(GTK_BOX(topbar), btn_pause_all);
    gtk_box_append(GTK_BOX(topbar), btn_clear_done);
    gtk_box_append(GTK_BOX(topbar), btn_settings);

    /* Row 2: Status Strip (VPN IP + Default Download Folder — NO Proxy UI) */
    GtkWidget *strip = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    g_ip_pill = gtk_button_new_with_label("IP: checking…");
    gtk_widget_add_css_class(g_ip_pill, "pill");
    gtk_widget_set_tooltip_text(g_ip_pill, "Click to refresh public IP");
    g_signal_connect(g_ip_pill, "clicked", G_CALLBACK(on_check_ip_clicked), NULL);

    GtkWidget *strip_spacer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_hexpand(strip_spacer, TRUE);

    g_folder_pill = gtk_button_new();
    gtk_widget_add_css_class(g_folder_pill, "pill");
    GtkWidget *folder_inner = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget *folder_ico = gtk_image_new_from_icon_name("folder-symbolic");
    gtk_image_set_pixel_size(GTK_IMAGE(folder_ico), 14);
    g_folder_pill_lbl = gtk_label_new("…");
    gtk_label_set_ellipsize(GTK_LABEL(g_folder_pill_lbl), PANGO_ELLIPSIZE_MIDDLE);
    gtk_label_set_max_width_chars(GTK_LABEL(g_folder_pill_lbl), 42);
    gtk_box_append(GTK_BOX(folder_inner), folder_ico);
    gtk_box_append(GTK_BOX(folder_inner), g_folder_pill_lbl);
    gtk_button_set_child(GTK_BUTTON(g_folder_pill), folder_inner);
    g_signal_connect(g_folder_pill, "clicked", G_CALLBACK(on_folder_pill_clicked), NULL);

    gtk_box_append(GTK_BOX(strip), g_ip_pill);
    gtk_box_append(GTK_BOX(strip), strip_spacer);
    gtk_box_append(GTK_BOX(strip), g_folder_pill);

    /* Quota Alert Banner */
    g_quota_banner = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 12);
    gtk_widget_add_css_class(g_quota_banner, "quota-banner");
    gtk_widget_set_visible(g_quota_banner, FALSE);

    GtkWidget *q_ico = gtk_image_new_from_icon_name("dialog-warning-symbolic");
    gtk_image_set_pixel_size(GTK_IMAGE(q_ico), 20);
    gtk_widget_add_css_class(q_ico, "quota-title");

    GtkWidget *q_text_col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_widget_set_hexpand(q_text_col, TRUE);
    GtkWidget *q_title = gtk_label_new("MEGA Quota Limit Reached");
    gtk_widget_add_css_class(q_title, "quota-title");
    gtk_label_set_xalign(GTK_LABEL(q_title), 0.0f);
    g_quota_msg_lbl = gtk_label_new("Switch your VPN server — megavolt will detect the new IP and resume automatically.");
    gtk_widget_add_css_class(g_quota_msg_lbl, "quota-msg");
    gtk_label_set_xalign(GTK_LABEL(g_quota_msg_lbl), 0.0f);
    gtk_label_set_wrap(GTK_LABEL(g_quota_msg_lbl), TRUE);
    gtk_label_set_wrap_mode(GTK_LABEL(g_quota_msg_lbl), PANGO_WRAP_WORD_CHAR);
    gtk_box_append(GTK_BOX(q_text_col), q_title);
    gtk_box_append(GTK_BOX(q_text_col), g_quota_msg_lbl);

    GtkWidget *q_check_btn = make_btn("Check IP Now", "btn-amber", FALSE);
    GtkWidget *q_res_btn = make_btn("Resume All Now", NULL, FALSE);
    g_signal_connect(q_check_btn, "clicked", G_CALLBACK(on_check_ip_clicked), NULL);
    g_signal_connect(q_res_btn, "clicked", G_CALLBACK(on_resume_all_clicked), NULL);

    gtk_box_append(GTK_BOX(g_quota_banner), q_ico);
    gtk_box_append(GTK_BOX(g_quota_banner), q_text_col);
    gtk_box_append(GTK_BOX(g_quota_banner), q_check_btn);
    gtk_box_append(GTK_BOX(g_quota_banner), q_res_btn);

    /* Filter Toolbar */
    GtkWidget *toolbar = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    const char *tab_titles[5] = {"All  0", "Active  0", "Paused / Quota  0", "Completed  0", "Failed  0"};
    for (int i = 0; i < 5; i++) {
        g_tab_btns[i] = gtk_button_new_with_label(tab_titles[i]);
        gtk_widget_add_css_class(g_tab_btns[i], "tab-btn");
        if (i == 0) gtk_widget_add_css_class(g_tab_btns[i], "active");
        g_signal_connect(g_tab_btns[i], "clicked", G_CALLBACK(on_tab_clicked), GINT_TO_POINTER(i));
        gtk_box_append(GTK_BOX(toolbar), g_tab_btns[i]);
    }
    GtkWidget *tb_spacer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_hexpand(tb_spacer, TRUE);
    g_search_entry = gtk_search_entry_new();
    gtk_widget_set_size_request(g_search_entry, 230, -1);
    g_object_set(g_search_entry, "placeholder-text", "Filter by filename…", NULL);
    g_signal_connect(g_search_entry, "search-changed", G_CALLBACK(on_search_changed), NULL);
    gtk_box_append(GTK_BOX(toolbar), tb_spacer);
    gtk_box_append(GTK_BOX(toolbar), g_search_entry);

    /* Main Content Stack */
    g_stack = gtk_stack_new();
    gtk_widget_set_vexpand(g_stack, TRUE);
    gtk_widget_set_hexpand(g_stack, TRUE);
    gtk_stack_set_transition_type(GTK_STACK(g_stack), GTK_STACK_TRANSITION_TYPE_NONE);

    GtkWidget *sw = gtk_scrolled_window_new();
    gtk_widget_set_vexpand(sw, TRUE);
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(sw), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_scrolled_window_set_kinetic_scrolling(GTK_SCROLLED_WINDOW(sw), TRUE);

    g_list_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_widget_set_margin_end(g_list_box, 6);
    gtk_scrolled_window_set_child(GTK_SCROLLED_WINDOW(sw), g_list_box);

    /* Empty State Page */
    GtkWidget *empty_page = gtk_box_new(GTK_ORIENTATION_VERTICAL, 12);
    gtk_widget_add_css_class(empty_page, "empty-card");
    gtk_widget_set_halign(empty_page, GTK_ALIGN_CENTER);
    gtk_widget_set_valign(empty_page, GTK_ALIGN_CENTER);
    GtkWidget *empty_ico = gtk_image_new_from_icon_name("network-transmit-receive-symbolic");
    gtk_image_set_pixel_size(GTK_IMAGE(empty_ico), 36);
    gtk_widget_add_css_class(empty_ico, "brand-icon");
    GtkWidget *empty_h = gtk_label_new("No downloads yet");
    gtk_widget_add_css_class(empty_h, "brand-name");
    GtkWidget *empty_p = gtk_label_new("Add MEGA file/folder links, password-protected #P! links, or MegaCrypter links.");
    gtk_widget_add_css_class(empty_p, "muted");
    gtk_label_set_wrap(GTK_LABEL(empty_p), TRUE);
    GtkWidget *empty_btn = make_btn("+ Add Links (Ctrl+N)", "btn-primary", FALSE);
    gtk_widget_set_halign(empty_btn, GTK_ALIGN_CENTER);
    g_signal_connect(empty_btn, "clicked", G_CALLBACK(on_add_links_clicked), NULL);
    gtk_box_append(GTK_BOX(empty_page), empty_ico);
    gtk_box_append(GTK_BOX(empty_page), empty_h);
    gtk_box_append(GTK_BOX(empty_page), empty_p);
    gtk_box_append(GTK_BOX(empty_page), empty_btn);

    /* No Match Page */
    GtkWidget *nomatch_page = gtk_box_new(GTK_ORIENTATION_VERTICAL, 12);
    gtk_widget_add_css_class(nomatch_page, "empty-card");
    gtk_widget_set_halign(nomatch_page, GTK_ALIGN_CENTER);
    gtk_widget_set_valign(nomatch_page, GTK_ALIGN_CENTER);
    GtkWidget *nm_h = gtk_label_new("No matching downloads");
    gtk_widget_add_css_class(nm_h, "brand-name");
    GtkWidget *nm_p = gtk_label_new("No items match the current filter or filename search.");
    gtk_widget_add_css_class(nm_p, "muted");
    GtkWidget *nm_btn = make_btn("Show All Downloads", NULL, FALSE);
    gtk_widget_set_halign(nm_btn, GTK_ALIGN_CENTER);
    g_signal_connect(nm_btn, "clicked", G_CALLBACK(on_reset_filter_clicked), NULL);
    gtk_box_append(GTK_BOX(nomatch_page), nm_h);
    gtk_box_append(GTK_BOX(nomatch_page), nm_p);
    gtk_box_append(GTK_BOX(nomatch_page), nm_btn);

    gtk_stack_add_named(GTK_STACK(g_stack), empty_page, "empty");
    gtk_stack_add_named(GTK_STACK(g_stack), nomatch_page, "no-match");
    gtk_stack_add_named(GTK_STACK(g_stack), sw, "list");

    gtk_box_append(GTK_BOX(shell), topbar);
    gtk_box_append(GTK_BOX(shell), strip);
    gtk_box_append(GTK_BOX(shell), g_quota_banner);
    gtk_box_append(GTK_BOX(shell), toolbar);
    gtk_box_append(GTK_BOX(shell), g_stack);

    /* Toast overlay */
    g_toast_revealer = gtk_revealer_new();
    gtk_revealer_set_transition_type(GTK_REVEALER(g_toast_revealer), GTK_REVEALER_TRANSITION_TYPE_SLIDE_UP);
    gtk_widget_set_halign(g_toast_revealer, GTK_ALIGN_END);
    gtk_widget_set_valign(g_toast_revealer, GTK_ALIGN_END);
    gtk_widget_set_margin_end(g_toast_revealer, 20);
    gtk_widget_set_margin_bottom(g_toast_revealer, 20);
    gtk_widget_set_can_target(g_toast_revealer, FALSE);

    GtkWidget *toast_box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_widget_add_css_class(toast_box, "toast-box");
    g_toast_lbl = gtk_label_new("");
    gtk_label_set_wrap(GTK_LABEL(g_toast_lbl), TRUE);
    gtk_box_append(GTK_BOX(toast_box), g_toast_lbl);
    gtk_revealer_set_child(GTK_REVEALER(g_toast_revealer), toast_box);

    gtk_overlay_set_child(GTK_OVERLAY(overlay), shell);
    gtk_overlay_add_overlay(GTK_OVERLAY(overlay), g_toast_revealer);

    gtk_window_set_child(g_win, overlay);
    gtk_window_present(g_win);

    goRenderMainUI();
}

static void mv_configure_renderer(void) {
    /*
     * GTK 4.16+ defaults to Vulkan on Wayland, which emits repeated
     * vkQueuePresentKHR() VK_SUBOPTIMAL_KHR Gdk-WARNINGs on some drivers/compositors.
     * Disable GDK Vulkan unless the user explicitly requested a GSK_RENDERER,
     * so GTK uses OpenGL (with automatic Cairo fallback).
     */
    const char *gsk_renderer = g_getenv("GSK_RENDERER");
    if (gsk_renderer && gsk_renderer[0] != '\0') {
        return;
    }

    const char *gdk_disable = g_getenv("GDK_DISABLE");
    if (!gdk_disable || gdk_disable[0] == '\0') {
        g_setenv("GDK_DISABLE", "vulkan", FALSE);
        return;
    }

    char **tokens = g_strsplit_set(gdk_disable, ": ", -1);
    gboolean skip = FALSE;
    for (int i = 0; tokens && tokens[i]; i++) {
        if (g_strcmp0(tokens[i], "vulkan") == 0 || g_strcmp0(tokens[i], "all") == 0) {
            skip = TRUE;
            break;
        }
    }
    g_strfreev(tokens);

    if (!skip) {
        char *next = g_strdup_printf("%s:vulkan", gdk_disable);
        g_setenv("GDK_DISABLE", next, TRUE);
        g_free(next);
    }
}

int mv_run_app(const char *title) {
    mv_configure_renderer();
    g_app_title = g_strdup(title ? title : "megavolt");
    g_app = gtk_application_new("dev.megavolt.app", G_APPLICATION_NON_UNIQUE);
    g_signal_connect(g_app, "activate", G_CALLBACK(on_activate), NULL);
    int status = g_application_run(G_APPLICATION(g_app), 0, NULL);

    if (g_toast_timer != 0) {
        g_source_remove(g_toast_timer);
        g_toast_timer = 0;
    }
    if (g_rows) {
        g_hash_table_destroy(g_rows);
        g_rows = NULL;
    }
    g_win = NULL;
    g_object_unref(g_app);
    g_app = NULL;
    g_free(g_app_title);
    g_app_title = NULL;
    return status;
}

static gboolean quit_idle(gpointer user_data) {
    (void)user_data;
    if (g_app) {
        g_application_quit(G_APPLICATION(g_app));
    }
    return G_SOURCE_REMOVE;
}

void mv_quit(void) {
    g_idle_add(quit_idle, NULL);
}
