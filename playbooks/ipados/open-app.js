// Opens an app by its name, from anywhere.
// args: name, as Spotlight finds it, such as "Safari"
// ends: the app is open, as it was left; if it is not installed, the App Store or another app is: check the picture
if (!args.name) throw "args.name is missing";
home(); // Spotlight does not open by key over every app
key("cmd+space", {wait_ms: 500});
type(args.name, {wait_ms: 700}); // it searches while the text is already there
if (!changed()) throw "Spotlight did not open";
key("enter");
