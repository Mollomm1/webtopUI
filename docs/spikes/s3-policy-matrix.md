# S3: Policy matrix

Date: 2026-12-08. Selkies 2.3 in LinuxServer images.

## Question
What exactly do the Selkies/LinuxServer environment variables and the `|locked`
suffix do, per image, and can webtopUI rely on them to enforce policies?

## Method
`test/integration/policy_test.go` starts an image with the environment produced
by `policy.Env` for a set of policies, connects to its WebSocket with the
session credentials, and reads the `settings` message the Selkies server sends
to every client. It asserts each value and its `locked` flag. The raw settings
messages are kept as fixtures in `test/integration/testdata/<image>/`, with the
image digest in `IMAGE`.

```sh
WEBTOPUI_TEST_IMAGE=lscr.io/linuxserver/chromium:latest make integration
```

## Matrix

Five policy sets were run on each image. All checks pass on every image.

| Case | Policies |
|---|---|
| `defaults` | Nothing set: the built-in defaults |
| `locked_down` | No clipboard, no file transfers, no printing, audio, webcam or gamepad, microphone requested without audio, hardened desktop |
| `clipboard_in_upload_only` | Clipboard local → session only, uploads only |
| `clipboard_out_download_only` | Clipboard session → local only, downloads only, microphone, webcam, app installer |
| `kiosk` | Kiosk with the app installer requested (kiosk wins) |

| Image | Base | Version tested |
|---|---|---|
| `webtop:ubuntu-xfce` | Ubuntu 26.04 | `c069b8aa-ls16` |
| `webtop:alpine-xfce` | Alpine 3.25 | `2f243c54-ls6` |
| `chromium` | Debian 13 | `227704bc-ls67` |
| `firefox` | Ubuntu 26.04 | `1161.0.1build1-1xtradeb1.2404.1-ls143` |
| `libreoffice` | Alpine 3.25 | `25.8.7.3-r5-ls15` |
| `keepassxc` | Alpine 3.25 | `2.8.0-r1-ls142` |

The digests are in each fixture directory's `IMAGE` file. The other images in
the built-in registry share the same LinuxServer Selkies base image and init
scripts. They are not run in this matrix yet; extending it is a matter of
setting `WEBTOPUI_TEST_IMAGE`.

## Findings
- **Clipboard direction**: `SELKIES_ENABLE_CLIPBOARD` takes `true`, `false`,
  `in` (local → session only) or `out` (session → local only). The client
  removes the toggle for the disallowed direction entirely (seen in the E2E
  test), so "locked" is visible as a missing control.
- **File transfers**: `SELKIES_FILE_TRANSFERS` is a list (`upload,download`,
  `upload`, `download`, or `none`). A list cannot be changed by the client, so
  it needs no `|locked`. With `none` the Files panel is hidden too
  (`SELKIES_UI_SIDEBAR_SHOW_FILES=false`).
- **`|locked`** works for booleans (`false|locked`): the client shows the
  setting and cannot change it.
- **LinuxServer init quirks**:
  - It rewrites `SELKIES_WEBCAM_ENABLED` to `true` unless `NO_WEBCAM` is set,
    so a disabled webcam needs `NO_WEBCAM=true` as well; an allowed webcam ends
    up unlocked (the user may toggle it).
  - It **enables Selkies command messages** (`SELKIES_COMMAND_ENABLED`, used
    by the app installer to run programs in the session) unless
    `HARDEN_DESKTOP` is set or the variable is already set. Upstream Selkies
    defaults them off. webtopUI sets the variable explicitly: on only with the
    app installer and neither kiosk nor hardening (off by default).
  - Without `NO_GAMEPAD` it creates virtual joystick devices; with it, it
    writes `false|locked` for gamepads and players 2–4 itself.
  - `HARDEN_DESKTOP` implies `DISABLE_SUDO`, `DISABLE_TERMINALS` and
    `DISABLE_OPEN_TOOLS`, and turns off printing, file transfers and commands
    **only when those variables are unset**. webtopUI always sets them, so the
    policy values win.
  - `HARDEN_OPENBOX` (kiosk) disables the window close button, mouse-button
    menus and window-manager key bindings, restarts the app when it exits, and
    stops session switching.
- **Sharing**: `SELKIES_ENABLE_SHARING/SHARED/COLLAB/PLAYER2-4` accept
  `false|locked`; all are forced off until webtopUI's own sharing (Phase 2).
- **Not checked**: the `WATERMARK_LOCATION` range from PLAN §7. Watermarks
  arrive in Phase 2.
- **Origins**: webtopUI sets `SELKIES_ALLOWED_ORIGINS` to the session origin
  and `SELKIES_FRAME_ANCESTORS` to the dashboard. The settings also carry a
  public TURN server default, unused because the mode is `websockets`.

## Consequences
The translator (`internal/policy/translate.go`) encodes these findings, its
output is pinned by golden files, and the integration test is the regression
check when images are updated (risk R1).
