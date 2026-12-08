package policy

import "strconv"

// Image families.
const (
	FamilyWebtop = "webtop" // full desktop (linuxserver/webtop)
	FamilyApp    = "app"    // single-app LinuxServer Selkies image
	FamilyCustom = "custom" // anything else
)

// WatermarkPath is where the manager puts a session's watermark PNG.
const WatermarkPath = "/usr/share/webtopui/watermark.png"

// watermarkLocations maps positions to Selkies' WATERMARK_LOCATION enum.
var watermarkLocations = map[string]int{"top_left": 1, "top_right": 2, "bottom_left": 3, "bottom_right": 4,
	"center": 5, "animated": 6}

// locked renders a boolean the client cannot change (Selkies "|locked").
func locked(b bool) string { return strconv.FormatBool(b) + "|locked" }

// Env translates a resolved policy to Selkies / LinuxServer container env.
// Variable names and semantics were verified against Selkies 2.3.0 in
// lscr.io/linuxserver/webtop:ubuntu-xfce (see docs/spikes/s3-policy-matrix.md).
func Env(r Resolved) map[string]string {
	env := map[string]string{}

	// Clipboard: "true" both ways, "in" client→session only, "out" session→client only.
	up, down := r.Bool(ClipboardUp), r.Bool(ClipboardDown)
	clip := "false"
	switch {
	case up && down:
		clip = "true"
	case up:
		clip = "in"
	case down:
		clip = "out"
	}
	env["SELKIES_ENABLE_CLIPBOARD"] = clip + "|locked"
	env["SELKIES_CLIPBOARD_SEAMLESS"] = locked(r.Bool(ClipboardSeamless))
	env["SELKIES_ENABLE_BINARY_CLIPBOARD"] = locked(r.Bool(ClipboardBinary))
	if !up && !down {
		env["SELKIES_UI_SIDEBAR_SHOW_CLIPBOARD"] = "false"
	}

	// File transfers: a single list value cannot be changed by the client.
	var ft string
	switch u, d := r.Bool(Uploads), r.Bool(Downloads); {
	case u && d:
		ft = "upload,download"
	case u:
		ft = "upload"
	case d:
		ft = "download"
	default:
		ft = "none"
		env["SELKIES_UI_SIDEBAR_SHOW_FILES"] = "false"
	}
	env["SELKIES_FILE_TRANSFERS"] = ft
	env["SELKIES_PRINTING_ENABLED"] = locked(r.Bool(Printing))

	audio := r.Bool(Audio)
	env["SELKIES_AUDIO_ENABLED"] = locked(audio)
	env["SELKIES_MICROPHONE_ENABLED"] = locked(audio && r.Bool(Microphone))
	// LinuxServer's init rewrites SELKIES_WEBCAM_ENABLED=true (and sets up the
	// gamepad devices) unless NO_WEBCAM / NO_GAMEPAD is set, so those are the
	// switches that actually turn the devices off (verified in spike S3).
	env["SELKIES_WEBCAM_ENABLED"] = locked(r.Bool(Webcam))
	if !r.Bool(Webcam) {
		env["NO_WEBCAM"] = "true"
		env["SELKIES_UI_SIDEBAR_SHOW_WEBCAM"] = "false"
	}
	env["SELKIES_GAMEPAD_ENABLED"] = locked(r.Bool(Gamepad))
	if !r.Bool(Gamepad) {
		env["NO_GAMEPAD"] = "true"
		env["SELKIES_UI_SIDEBAR_SHOW_GAMEPADS"] = "false"
	}

	harden := r.Bool(HardenDesktop)
	env["DISABLE_SUDO"] = strconv.FormatBool(harden || !r.Bool(Sudo))
	if harden {
		env["HARDEN_DESKTOP"] = "true"
	}
	if r.Bool(Kiosk) {
		env["HARDEN_OPENBOX"] = "true"
		env["SELKIES_WM_MAXIMIZE"] = "true|locked"
		env["SELKIES_WM_DECORATIONS"] = "false"
	}
	// Selkies "command" messages run programs in the session on behalf of the
	// web client (the app installer uses them). LinuxServer's init turns them
	// on unless HARDEN_DESKTOP is set, which would let a kiosk or hardened
	// user run anything by sending messages over the WebSocket. Allow them
	// only together with the app installer.
	commands := r.Bool(AppInstall) && !harden && !r.Bool(Kiosk)
	env["SELKIES_COMMAND_ENABLED"] = locked(commands)
	if !commands {
		env["SELKIES_UI_SIDEBAR_SHOW_APPS"] = "false"
	}

	// Sessions run in Selkies secure mode (the manager sets
	// SELKIES_MASTER_TOKEN and provisions one token per participant), so the
	// gateway's tokens decide who views and who controls. Several pages may
	// join one session (owner, shares, admin shadowing); Selkies' own sharing
	// links, collaboration and extra gamepad players stay off.
	env["SELKIES_ENABLE_SHARING"] = "true|locked"
	for _, k := range []string{"SELKIES_ENABLE_SHARED", "SELKIES_ENABLE_COLLAB",
		"SELKIES_ENABLE_PLAYER2", "SELKIES_ENABLE_PLAYER3", "SELKIES_ENABLE_PLAYER4"} {
		env[k] = "false|locked"
	}
	env["SELKIES_UI_SIDEBAR_SHOW_SHARING"] = "false"

	// Streaming profile: a single encoder locks it; ranges cap what the
	// client may pick ("initial,min-max").
	if enc := r.String(StreamingEncoder); enc != "" && enc != "any" {
		env["SELKIES_ENCODER"] = enc
	}
	if fps := r.Int(MaxFramerate); fps > 0 {
		env["SELKIES_FRAMERATE"] = strconv.Itoa(min(60, fps)) + ",8-" + strconv.Itoa(fps)
	}
	if kbps := r.Int(MaxVideoBitrate); kbps > 0 {
		env["SELKIES_VIDEO_BITRATE"] = strconv.Itoa(min(8000, kbps)) + ",100-" + strconv.Itoa(kbps)
	}
	env["SELKIES_SECOND_SCREEN"] = strconv.FormatBool(r.Bool(MultiMonitor))

	// Watermark: the manager writes a per-session PNG to WatermarkPath
	// before the container starts; Selkies composites it into every frame.
	if r.Bool(Watermark) {
		env["SELKIES_WATERMARK_PATH"] = WatermarkPath
		env["SELKIES_WATERMARK_LOCATION"] = strconv.Itoa(watermarkLocations[r.String(WatermarkLocation)])
	}
	return env
}

// Warning says a policy cannot be enforced on an image.
type Warning struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

// CompatWarnings lists policies that a workspace's image family does not
// honor. sources holds every value set for the workspace (system, its groups,
// the workspace itself); a policy is checked when any source turns it on.
func CompatWarnings(family string, sources ...Values) []Warning {
	on := func(k string) bool {
		for _, s := range sources {
			if b, ok := s[k].(bool); ok && b {
				return true
			}
		}
		return false
	}
	var w []Warning
	switch family {
	case FamilyCustom:
		w = append(w, Warning{Key: "*", Message: "Custom image: webtopUI can only enforce policies on images built on LinuxServer's Selkies base image (baseimage-selkies). Other images may ignore clipboard, file transfer, device and hardening settings, and must serve HTTP on port 3000 with basic auth from CUSTOM_USER/PASSWORD."})
	case FamilyWebtop:
		if on(Kiosk) {
			w = append(w, Warning{Key: Kiosk, Message: "Kiosk mode only applies to single-app images. Full desktops run their own window manager and ignore it; use \"Harden desktop\" instead."})
		}
	}
	return w
}

// PathRoutingWarning is shown when sudo is allowed under path routing: the
// session shares the dashboard's origin, so a user who can modify the web
// client inside the container could run script on that origin (PLAN §5.3).
func PathRoutingWarning(sources ...Values) []Warning {
	for _, s := range sources {
		if b, ok := s[Sudo].(bool); ok && b {
			return []Warning{{Key: Sudo, Message: "Reduced isolation: with path routing, sessions share the dashboard's origin. A user with sudo can modify the desktop's web client and run script there. Use subdomain routing, or keep sudo off."}}
		}
	}
	return nil
}
