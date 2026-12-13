# Vault

Browse video thumbnails in a macOS terminal after authenticating with Touch ID. Play videos in IINA.

```sh
vault [directory]         # browse and play
vault lock [directory]    # encrypt videos and cache previews
vault unlock [directory]  # restore videos and remove their cached previews
```

The directory defaults to the current directory and includes subdirectories. Build with `go build -o vault .`. Playback requires the IINA CLI. Generating previews requires `ffmpeg` and `ffprobe`.

Use the arrow keys to move, the trackpad or wheel to scroll, a click to select, and a double-click or `Enter` to play. Press `/` to search by video or folder, `p` to switch between grid and directory tree, and `q` to quit. The grid fits up to five videos per row. Trackpad scrolling moves the grid in terminal lines, with adjacent previews loaded ahead of time. Ghostty, Kitty and Rex display each preview at its original aspect ratio. Other color terminals use colored text blocks.

`vault lock` caches each video's midpoint frame in a sibling `.vault-thumbnails` directory while encrypting subsequent videos. The terminal shows progress for each task. Run it again to repair missing or damaged previews. Browsing locked videos reads only cached previews. Previews of plain videos stay in memory.

**Privacy** The video and thumbnail formats use a fixed key built into Vault. Touch ID controls access through the app. The files have no password protection.
