#ifndef MACTAB_TABLET_BRIDGE_H
#define MACTAB_TABLET_BRIDGE_H

#include <stdbool.h>
#include <stdint.h>

typedef struct {
    double x, y, width, height;
} MTRect;

bool MTAccessibilityTrusted(void);
uint32_t MTMainDisplay(void);
MTRect MTDisplayBounds(uint32_t displayID);
int MTDisplayRotation(uint32_t displayID);

// tool: 1 pen, 2 eraser (protocol v2 toolType)
void MTPostProximity(bool enter, int tool);
// kind: 0 hover, 1 down, 2 drag, 3 up
void MTPostPoint(int kind, double x, double y, double pressure,
                 double tiltX, double tiltY, uint32_t buttons, int tool);

#endif
