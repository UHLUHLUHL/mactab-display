# Reused source

The UHID wire packing and keyboard/mouse report descriptors in
`android/src/com/mactab/inputshare/UhidDevice.java` are adapted from
[Genymobile/scrcpy](https://github.com/Genymobile/scrcpy), commit
`a60891aea193d92e7e5c3942700eca63f9d19a5f` (Apache License 2.0).

Sources:

- `server/src/main/java/com/genymobile/scrcpy/control/UhidManager.java`
- `app/src/hid/hid_keyboard.c`
- `app/src/hid/hid_mouse.c`

Changes: standalone lifecycle, keyboard usages through 0xE7 for Korean language
keys, 16-bit relative mouse axes, no scrcpy video/audio or display association.
The same Android Binder service lookup pattern is used in `AndroidInput.java`.
The original license is included as `scrcpy-LICENSE`.

No scrcpy binary, native library, video stack, or global package installation is
required. No source in the existing MacTab client/server modules is patched.


The transition graphics are original implementations, based on Apple's published
Universal Control demonstration and support illustration (no Apple code or artwork
is included in the app):

- https://support.apple.com/en-us/102459
- https://www.apple.com/newsroom/videos/universal-control/Apple-Universal-Control-cc-us-_1280x720h.mp4
