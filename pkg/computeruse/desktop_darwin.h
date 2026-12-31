#pragma once
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>

typedef struct {
    int pid;
    uint32_t window, display;
    double x, y;
    int width, height, screen_width, screen_height;
} OXWindow;

bool ox_supported(void);
bool ox_has_screen(void);
bool ox_has_access(void);
char *ox_frontmost(void);
bool ox_focused(const char *bundle, OXWindow *out);
bool ox_empty_text_area(const char *bundle);
bool ox_visible(OXWindow w, int x, int y);
void *ox_screenshot(OXWindow w, int *length);

enum { OX_MOVE, OX_DOWN, OX_DRAG, OX_UP };
bool ox_mouse(OXWindow w, int action, int x, int y, int clicks);
bool ox_scroll(OXWindow w, int dx, int dy);
bool ox_key(OXWindow w, uint16_t code, bool shift, bool command, const uint16_t *text, int n);
