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
