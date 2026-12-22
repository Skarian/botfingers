package mcp

// What an agent reads: the instructions and the tools' descriptions. call.go turns a call into a request for the daemon.

const instructions = "Drives the user's real iPads and Android devices. When the user names one (\"my ipad\"), call connect with that name first: it checks the connections, tests touch and returns the screen. " +
	"Then loop: look at the last picture, do one action, look at the picture it returns (no separate screenshot needed). " +
	"If the project you work in lists a playbook for the job, run it with run_playbook instead of doing its steps yourself. " +
	"Coordinates are always pixels of the last full picture, x from its left and y from its top. " +
	"Every action has a number (#12); get_recording shows how it played out. " +
	"An error says what happened, then NEXT: what you or the user must do, then DETAILS for a bug report. Follow NEXT; don't just repeat the call."

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

var (
	numProp     = map[string]any{"type": "number"}
	fingersProp = map[string]any{"type": "integer", "description": "2 (default), 4 or 5"}

	tools = []tool{
		{"connect", "Connect to one of the user's devices by its name. Call this first, and again whenever an error or hint says so. Checks its Bluetooth, its screen mirroring and touch, and says exactly what the user must fix if one fails. It goes to the Home Screen and swipes there to test touch, which also finds an iPad's orientation. To stay in the app that is open, pass the orientation if you are sure of it (touch is then not tested). Returns the screen.", schema(nil,
			map[string]any{"device": map[string]any{"type": "string", "description": "its name, as the user says it (\"my ipad\"); not needed if there is only one"},
				"orientation": orientationProp("default auto: test it", "auto")})},
		{"list_devices", "The user's devices, and for each: whether the board's Bluetooth is connected to it (touch and keys) and whether its screen is mirroring to this computer. A device needs both.", schema(nil, map[string]any{})},
		{"pair_device", "Let a new device pair with the board's Bluetooth: the board waits 3 minutes for it, and lets go of the device it is connected to now. Returns what the user must do. Only for a device that is not in list_devices.", schema(nil, map[string]any{})},
		{"add_device", "Give a new device a name, once, or an old one another name. It must be mirroring and connected to the board's Bluetooth now: an error says what the user must do. Goes to the Home Screen and tests that touches arrive on the screen that is mirrored. Ask the user for the name if they gave none.", schema([]string{"name"},
			map[string]any{"name": map[string]any{"type": "string", "description": "such as \"my ipad\""},
				"android": map[string]any{"type": "boolean", "description": "true for an Android device: a phone or tablet with Android (default false)"}})},
		{"remove_device", "Forget a device; it must pair again to come back. Only when the user asks.", schema([]string{"name"}, map[string]any{"name": map[string]any{"type": "string"}})},
		{"set_orientation", "Say which way round the iPad is, without leaving the app (an Android device never needs it). Needed only when an error says the screen turned, or touches land on the opposite side. The picture shows portrait or landscape; plain or reversed only shows in where touches land: if one is wrong, use the other. Not sure: call connect.", schema([]string{"orientation"},
			map[string]any{"orientation": orientationProp("")})},
		{"screenshot", "The screen now, if it changed since your last picture. Every action returns a picture already, taken once the screen was at rest; use this only when something was still loading in it.", schema(nil, map[string]any{})},
		{"zoom", "Part of your last full picture in full detail, to read small text (not the screen now: take a screenshot for that). Its pixels are not coordinates: keep using those of the full picture.", schema([]string{"x1", "y1", "x2", "y2"},
			map[string]any{"x1": numProp, "y1": numProp, "x2": numProp, "y2": numProp})},
		{"tap", "Tap at x, y.", schema([]string{"x", "y"}, map[string]any{"x": numProp, "y": numProp,
			"count": map[string]any{"type": "integer", "description": "2 is a double tap (default 1)"}})},
		{"longpress", "Press and hold at x, y.", schema([]string{"x", "y"}, map[string]any{"x": numProp, "y": numProp,
			"duration_ms": map[string]any{"type": "integer", "description": "default 1000"}})},
		{"swipe", "Swipe from x1, y1 to x2, y2 to scroll: the content moves with the finger and stops where it stops. Start away from the screen edges. iPadOS swallows about the first 16 px of any stroke. flick lets go while moving, so the content flies on, a different distance each time: for big jumps and system gestures.", schema([]string{"x1", "y1", "x2", "y2"},
			map[string]any{"x1": numProp, "y1": numProp, "x2": numProp, "y2": numProp,
				"flick":   map[string]any{"type": "boolean", "description": "let go while still moving (default false)"},
				"fingers": map[string]any{"type": "integer", "description": "default 1; 2 pans or tilts a map, 4 or 5 switch apps; not 3"}})},
		{"scroll_capture", "Read a long screen: swipes about half a screen at a time and returns every picture, until the end or max_swipes. Better than single swipes for reading.", schema(nil,
			map[string]any{"direction": map[string]any{"type": "string", "enum": []string{"down", "up"}, "description": "down: toward the end (default)"},
				"max_swipes": map[string]any{"type": "integer", "description": "default 5, at most 20"}})},
		{"drag", "One finger down at the first point, along the path without a break, then up: sliders, scrubbing, drawing (many apps scroll instead unless their setting Draw with Finger is on). iPadOS may swallow about the first 16 px of movement, so check where a slider landed and correct it. With hold_ms about 800 it picks a thing up first (icons, list rows, text, files).", schema([]string{"path"},
			map[string]any{"path": map[string]any{"type": "array", "items": numProp, "description": "x1, y1, x2, y2, ...: two points or more, or only the next points while a finger is held down"},
				"hold_ms":     map[string]any{"type": "integer", "description": "hold still this long before moving (default 0)"},
				"duration_ms": map[string]any{"type": "integer", "description": "how long the move takes (default by its length)"},
				"keep_down":   map[string]any{"type": "boolean", "description": "leave the finger down at the end, to see where the thing would land. Then drag again or lift. It lets go by itself after 55 s; any other action lifts it first"}})},
		{"lift", "Let go of what a drag with keep_down holds.", schema(nil, map[string]any{})},
		{"pinch", "Pinch round x, y: scale above 1 zooms in, below 1 out.", schema([]string{"x", "y", "scale"},
			map[string]any{"x": numProp, "y": numProp, "scale": numProp, "fingers": fingersProp,
				"duration_ms": map[string]any{"type": "integer", "description": "default 400"}})},
		{"rotate", "Turn two fingers round x, y, clockwise by degrees (negative: the other way).", schema([]string{"x", "y", "degrees"},
			map[string]any{"x": numProp, "y": numProp, "degrees": numProp, "fingers": fingersProp,
				"duration_ms": map[string]any{"type": "integer", "description": "default 600"}})},
		{"type_text", "Type into the focused field (tap it first). ASCII only. Check the text on the picture: a web page can lose letters while it loads suggestions.",
			schema([]string{"text"}, map[string]any{"text": map[string]any{"type": "string"}})},
		{"press_key", "Press a key or combination: enter, esc, tab, backspace, space, up, down, left, right, cmd+a (an iPad), ctrl+a (Android), shift+tab ... On Android, back goes back.",
			schema([]string{"key"}, map[string]any{"key": map[string]any{"type": "string"}})},
		{"press_home", "Go to the Home Screen. If the app was opened from the App Library it goes back there; press again for the Home Screen.", schema(nil, map[string]any{})},
		{"run_playbook", "Run a playbook: a saved, tested script (.js) that does a whole job in one call. Use it for the jobs your project has one for; do everything else with the other tools. It stops where something goes wrong and says so. Returns a picture of the screen at its end. " +
			"To build or change a playbook, call this without file: it returns the guide.",
			schema(nil, map[string]any{"file": map[string]any{"type": "string", "description": "the full path of the playbook"},
				"args": map[string]any{"type": "object", "description": "what this playbook asks for, see the comment at its top"}})},
		{"get_recording", "How an action played out: the screen is recorded from 0.5 s before each to 1 s after its picture.", schema(nil,
			map[string]any{"action": map[string]any{"type": "integer", "description": "the action's number (default the last)"},
				"as":    map[string]any{"type": "string", "enum": []string{"sheet", "frame", "video"}, "description": "sheet: six frames in one picture (default); frame: the screen at at_ms, larger; video: makes an MP4 and returns its path"},
				"at_ms": map[string]any{"type": "integer", "description": "with frame: ms after the action began"},
				"files": map[string]any{"type": "boolean", "description": "also list the kept frames' files (default false)"}})},
	}
)

func orientationProp(note string, more ...string) map[string]any {
	p := map[string]any{"type": "string", "enum": append(more, "portrait", "landscape", "portrait_reversed", "landscape_reversed")}
	if note != "" {
		p["description"] = note
	}
	return p
}

func schema(required []string, props map[string]any) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}
