# Vault

Browse encrypted video thumbnails in a macOS terminal after authenticating with Touch ID. Play videos directly in IINA without plaintext ever touching disk.

```sh
vault [directory]         # browse and play
vault lock [directory]    # encrypt videos and embed previews
vault unlock [directory]  # restore videos
```

The directory defaults to the current directory and includes subdirectories. Build with `go build -o vault .`. Playback requires the IINA CLI (`iina`). Generating previews requires `ffmpeg` and `ffprobe`.

## Controls

- `←↑↓→` / `hjkl` — move selection
- `Enter` or double-click — play in IINA (keeps Vault open and preserves cached terminal previews)
- Trackpad / wheel — smooth line-level scrolling
- `/` — multi-term search across video and folder names (`Esc` clears)
- `p` / `Tab` — toggle between Grid view and compact Tree view (with live right-hand preview inspector on wide terminals)
- `s` — cycle sort order (Directory Tree, Size, Duration, Recent)
- `r` — jump to a random video
- `q` — quit

Ghostty, Kitty, and Rex render native aspect-ratio-preserving thumbnails via the Kitty graphics protocol. Other color terminals fall back to true-color half-blocks.

## Format & Privacy

`vault lock` encrypts videos in parallel and embeds each video's encrypted midpoint preview, duration, and resolution directly inside its `.vlt` file — no sidecar cache directories, and moving or renaming `.vlt` files never invalidates previews. Running `vault lock` again repairs any missing previews in place without re-encrypting video payloads.

The `.vlt` format uses a fixed key built into Vault. Touch ID controls access through the app; files do not have a separate password.
