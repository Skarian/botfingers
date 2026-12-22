# How to build a playbook

A playbook is a short script (.js) that does a job you do often: open a page, add an event, get an app into a known
state. It runs in one call (`run_playbook`), without a model looking at each step, so it is fast and always takes the
same way. Build one when a job comes back and its way hardly changes. For everything else, use the tools one by one.

## Build it

1. **Do the job once with the normal tools** and note each step that was needed: what you tapped, where, what you typed.
2. **Begin from anywhere.** The first steps must lead to a known place whatever is open: open the app by keyboard
   (below), then go to its first screen.
3. **Prefer keys to places.** Keys work wherever things stand. A tap fits only this device, this way round, with this
   layout; a banner or another tab bar moves everything.
4. **Write it down**, one step a line. Take what varies from `args`, and `throw` at the top if something is missing.
5. **Run it three times or more**, from different places: the Home Screen, another app, the app itself already open.
   Look at every picture. Fix what fails, then run all of them again. Make sure it can't pass by luck: opening Safari
   proves nothing if Safari was open.
6. **Save it** in your project as `playbooks/<system>/<job>.js`, and list it in the project's instructions for agents:
   the full job, its args, where it ends. An agent only uses what it knows of.

Begin the file with what a caller must know:

```js
// Opens a web page in a new Safari tab, from anywhere.
// args: url, such as "example.com"
// ends: the page is open in a new tab; the other tabs are untouched
if (!args.url) throw "args.url is missing";
home(); // Spotlight does not open by key over every app
key("cmd+space", {wait_ms: 500});
type("Safari", {wait_ms: 700}); // it searches while the text is already there
if (!changed()) throw "Spotlight did not open";
key("enter"); // watched: keys sent before Safari is in front are lost
key("cmd+t", {wait_ms: 500});
key("cmd+l", {wait_ms: 300}); // a new tab does not put the cursor in the address field
type(args.url, {wait_ms: 1200}); // Enter is lost while Safari still suggests a page it knows with a like address
key("enter");
wait(1000); // the page loads
```

Run it: `run_playbook` with `file` (the full path) and `args` (`{"url": "example.com"}`).

## What a playbook can use

Plain JavaScript (loops, conditions, functions) and nothing but this. No files, no network, no `await`.

| Function | Does |
|---|---|
| `key(name)` | a key or combination: `"enter"`, `"esc"`, `"tab"`, `"cmd+a"` |
| `type(text)` | types into the field that has the cursor; ASCII only |
| `home()` | goes to the Home Screen; may stop at the App Library if the app was opened from there |
| `tap(x, y, {count})` | taps; `count: 2` is a double tap |
| `longpress(x, y, {duration_ms})` | presses and holds |
| `swipe(x1, y1, x2, y2, {flick, fingers})` | scrolls; the content stops where the finger does, unless `flick` |
| `drag([x1, y1, x2, y2, ...], {hold_ms, duration_ms})` | one unbroken stroke; `hold_ms: 800` picks a thing up first |
| `wait(ms)` | waits, 10 s at most |
| `changed()` | whether the last step changed the screen |
| `picture()` | sends the caller a picture from the middle; 6 at most |
| `args` | what the caller passed |

- Every step waits by itself until the screen is at rest: safe, but 1.3 to 1.9 s each. `wait` is only for what comes
  later still, such as a page that loads.
- Every function takes `wait_ms` as an option too: go on after just that long, and don't check whether it did anything.
- The caller gets a picture of the end by itself, and whatever the script returns.
- 100 steps and 2 minutes at most.
- Coordinates are pixels of the caller's last picture, as with the tools. Say in the header which device and which way
  round they are for.

## Make it fast, last

Get it right with the steps' own waiting first. Then give `wait_ms` to one step after another, and run it again from
every place after each change. Leave the steps that open or close an app alone: keys sent before it is in front are
lost, or land in the app before. Too short a wait may only fail now and then, or end on the right page in the wrong tab:
compare the whole picture, not just the page. `get_recording` shows what a step really did.

## It runs blind, so make it stop

A playbook can't see. It goes on only as long as the screen answers:

- A tap or longpress that changes nothing stops it, and the caller gets the reason and a picture. If a tap may rightly
  change nothing, give it `wait_ms`.
- Keys and swipes don't stop it. Check with `if (!changed()) throw "the list did not open";` where it matters.
- **Never delete, send, buy or post in a playbook.** End it one step before and let the caller look and decide.
- A small playbook that ends in a known place beats a long one. Several can be run one after the other.

## Good to know about iPadOS

- `key("cmd+space")` opens Spotlight on the Home Screen, with its last text selected: just type over it. Over an app it
  may do nothing (it did in Safari), so call `home()` first.
- Spotlight opens its best guess: an app that is not installed leads to the App Store, and "Maps" may be another maker's.
- In Safari `cmd+t` opens a tab, `cmd+l` goes to the address field, `cmd+w` closes the tab.
- While Safari changes its suggestion from a page it knows to the address you typed, it ignores Enter: wait 1.2 s.
- iPadOS swallows about the first 16 px of any stroke: make swipes and drags longer than that.
