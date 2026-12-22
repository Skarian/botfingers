package touch

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// typeMost keeps one `type` line well inside a single Bluetooth write.
const typeMost = 160

var errNothingToType = errors.New("nothing typeable in that text (the board types ASCII only)")

// Typeable is what the board can type of a text: printable ASCII, one key per character. Accents go, the rest is
// dropped.
func Typeable(text string) string {
	var out strings.Builder
	for _, r := range norm.NFD.String(text) {
		if r >= 0x20 && r <= 0x7e && !unicode.Is(unicode.Mn, r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// Type types text into the field that has the focus. Spaces go as their own key: inside a `type` line iOS dropped
// every one ("coffee near East Broadway" came out "coffeenearEastBroadway" in Maps, 2026-10-21).
func (h *Hand) Type(ctx context.Context, text string) error {
	text = Typeable(text)
	if text == "" {
		return errNothingToType
	}
	for i, word := range strings.Split(text, " ") {
		if i > 0 {
			if err := h.Key(ctx, "space"); err != nil {
				return err
			}
		}
		for word != "" {
			n := min(len(word), typeMost)
			if err := h.send(ctx, "type %s", word[:n]); err != nil {
				return err
			}
			word = word[n:]
		}
	}
	return nil
}

// Key presses a key or a combination such as cmd+a.
func (h *Hand) Key(ctx context.Context, combo string) error { return h.send(ctx, "key %s", combo) }

// Consumer keys (HID usage page 0C).
const (
	IPadHome    = 64 // Menu: over Bluetooth iPadOS ignores the one named Home
	AndroidHome = 547
	AndroidBack = 548
)

// Media presses a consumer key. Home on the Home Screen already changes nothing.
func (h *Hand) Media(ctx context.Context, key int) error { return h.send(ctx, "media %d", key) }
