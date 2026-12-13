# Bubble Tea v2.1.0 local patch

Source: https://github.com/charmbracelet/bubbletea/tree/v2.1.0

This directory contains the original runtime Go sources, module files and MIT
license. Vault adds `View.DisableScrollOptimization` and honors it before each
terminal render. The upstream renderer always enables hard scrolling on macOS;
its full-width scroll-region and insert/delete-line commands move Kitty image
placements even when the preview text and selected video have not changed.

Vault opts out only while the native image grid is visible. Text cell
diffing stays enabled. Scrolling repositions cached images and only transmits
new thumbnails.
Setting the flag on each frame also covers renderer resets and preview toggles.

Vault also adds `View.FrameOutput`. Each render queues one-shot graphics
commands and flushes them with the text, inside synchronized output when
supported. When several views arrive before a flush, all image commands
stay in order so that later placements can refer to earlier uploads.

When upgrading, retain these changes or replace them with the equivalent
upstream API if one becomes available. `TestGridScrollReusesTerminalImages`
checks the actual rendered terminal output and guards against scroll commands
and redundant thumbnail retransmission while scrolling the library.
